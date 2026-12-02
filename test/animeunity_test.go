package test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"UpscalerCLI/streaming"

	"github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

func newTestTLSClient(t *testing.T) tls_client.HttpClient {
	t.Helper()
	client, err := tls_client.NewHttpClient(
		tls_client.NewNoopLogger(),
		tls_client.WithTimeoutSeconds(10),
		tls_client.WithClientProfile(profiles.Chrome_150),
		tls_client.WithCookieJar(tls_client.NewCookieJar()),
	)
	if err != nil {
		t.Fatalf("NewHttpClient() error = %v", err)
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

func TestAnimeUnitySearchArchiveEndpointAndPagination(t *testing.T) {
	const query = `one piece "red"`

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %q, want GET", r.Method)
		}
		if r.URL.Path != "/api/archive" {
			t.Errorf("path = %q, want /api/archive", r.URL.Path)
		}
		if got := r.URL.Query().Get("query"); got != query {
			t.Errorf("query = %q, want %q", got, query)
		}
		if got := r.Header.Get("Accept"); !strings.Contains(got, "application/json") {
			t.Errorf("Accept = %q, want JSON", got)
		}
		if got := r.Header.Get("Accept-Language"); !strings.Contains(got, "it-IT") {
			t.Errorf("Accept-Language = %q, want Italian", got)
		}
		if got := r.Header.Get("Referer"); got != server.URL+"/archive?query=one+piece+%22red%22" {
			t.Errorf("Referer = %q, want archive page URL", got)
		}
		if got := r.Header.Get("User-Agent"); got == "" {
			t.Error("User-Agent header is missing")
		}

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("page") {
		case "1":
			_, _ = fmt.Fprint(w, `{"current_page":1,"last_page":2,"total":3,"data":[{"id":4821,"slug":"nana","title":"Nana","images":{"poster":"https://img.example/nana.jpg"}},{"id":762,"slug":"one-piece-red","title":"","title_it":"Film Red","images":{"cover":"https://img.example/red.jpg"}}]}`)
		case "2":
			_, _ = fmt.Fprint(w, `{"current_page":2,"last_page":2,"total":3,"data":[{"id":9001,"slug":"nana-special","title":"Nana Special","images":{"banner":"https://img.example/special.jpg"}}]}`)
		default:
			t.Errorf("unexpected page parameter %q", r.URL.Query().Get("page"))
			http.Error(w, "unexpected page", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	client := streaming.NewAnimeUnityClient()
	client.BaseURL = server.URL
	client.HTTP = newTestTLSClient(t)
	got, err := client.Search(context.Background(), query)
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("Search() returned %d results, want 3: %#v", len(got), got)
	}
	if got[0].Name != "Nana" || got[0].URL != server.URL+"/anime/4821-nana" || got[0].Cover != "https://img.example/nana.jpg" {
		t.Errorf("first result = %#v", got[0])
	}
	if got[1].Name != "Film Red" || got[1].URL != server.URL+"/anime/762-one-piece-red" || got[1].Cover != "https://img.example/red.jpg" {
		t.Errorf("second result = %#v", got[1])
	}
	if got[2].Name != "Nana Special" || got[2].Cover != "https://img.example/special.jpg" {
		t.Errorf("third result = %#v", got[2])
	}
}

func TestAnimeUnityDefaultHostIsCurrentDomain(t *testing.T) {
	client := streaming.NewAnimeUnityClient()
	if client.BaseURL != "https://animeunity.cv" {
		t.Fatalf("BaseURL = %q, want https://animeunity.cv", client.BaseURL)
	}
	if client.HTTP == nil {
		t.Fatal("TLS client is nil")
	}
	if !strings.Contains(client.UserAgent, "Chrome/150.0.0.0") {
		t.Fatalf("UserAgent = %q, want Chrome 150 to match the TLS profile", client.UserAgent)
	}
}

func TestAnimeUnitySearchEmptyAndMalformedResponses(t *testing.T) {
	t.Run("empty query does not request the archive", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("empty query unexpectedly made an HTTP request")
		}))
		defer server.Close()

		client := streaming.NewAnimeUnityClient()
		client.BaseURL = server.URL
		client.HTTP = newTestTLSClient(t)
		got, err := client.Search(context.Background(), "  ")
		if err != nil {
			t.Fatalf("Search() error = %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("Search() returned %d results, want 0", len(got))
		}
	})

	t.Run("malformed JSON", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"current_page":1,"last_page":`)
		}))
		defer server.Close()

		client := streaming.NewAnimeUnityClient()
		client.BaseURL = server.URL
		client.HTTP = newTestTLSClient(t)
		if _, err := client.Search(context.Background(), "nana"); err == nil {
			t.Fatal("Search() error = nil, want malformed JSON error")
		}
	})

	t.Run("HTTP error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "not found", http.StatusNotFound)
		}))
		defer server.Close()

		client := streaming.NewAnimeUnityClient()
		client.BaseURL = server.URL
		client.HTTP = newTestTLSClient(t)
		if _, err := client.Search(context.Background(), "nana"); err == nil {
			t.Fatal("Search() error = nil, want HTTP error")
		}
	})

	t.Run("forbidden response is not retried", func(t *testing.T) {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests++
			http.Error(w, `{"error_code":1006,"retryable":false}`, http.StatusForbidden)
		}))
		defer server.Close()

		client := streaming.NewAnimeUnityClient()
		client.BaseURL = server.URL
		client.HTTP = newTestTLSClient(t)
		if _, err := client.Search(context.Background(), "nana"); err == nil {
			t.Fatal("Search() error = nil, want HTTP error")
		}
		if requests != 1 {
			t.Fatalf("forbidden request count = %d, want 1", requests)
		}
	})
}
