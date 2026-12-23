package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSanitizeName(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"Anime Name", "Anime Name"},
		{"a<b:c|d\"e?f*", "a_b_c_d_e_f_"},
		{"  spaced  ", "spaced"},
		{"...dots...", "dots"},
		{".", "_"},
		{"..", "_"},
		{"", "_"},
		{"CON", "_CON"},
		{"COM1.txt", "_COM1.txt"},
		{"Prn.log", "_Prn.log"},
		{"LPT9", "_LPT9"},
		{"normale anime", "normale anime"},
	}
	for _, tt := range tests {
		if got := sanitizeName(tt.in); got != tt.want {
			t.Errorf("sanitizeName(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestUniqueFilePathNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	base := "Anime - Episodio 01 [1080p]"

	// Primo: non esiste, restituisce base.ext
	p1 := uniqueFilePath(dir, base, "mp4")
	if p1 != filepath.Join(dir, base+".mp4") {
		t.Errorf("p1 = %q, want %q", p1, filepath.Join(dir, base+".mp4"))
	}
	// Crea il file
	if err := os.WriteFile(p1, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Secondo: deve diventare (1)
	p2 := uniqueFilePath(dir, base, "mp4")
	if p2 != filepath.Join(dir, base+" (1).mp4") {
		t.Errorf("p2 = %q, want %q", p2, filepath.Join(dir, base+" (1).mp4"))
	}
	if err := os.WriteFile(p2, []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Terzo: (2)
	p3 := uniqueFilePath(dir, base, "mp4")
	if p3 != filepath.Join(dir, base+" (2).mp4") {
		t.Errorf("p3 = %q, want %q", p3, filepath.Join(dir, base+" (2).mp4"))
	}
	// Nessun file esistente è stato sovrascritto
	if c, _ := os.ReadFile(p1); string(c) != "x" {
		t.Error("file originale sovrascritto")
	}
	if c, _ := os.ReadFile(p2); string(c) != "y" {
		t.Error("file (1) sovrascritto")
	}
}

func TestParseDownloadFileName(t *testing.T) {
	ep, q := parseDownloadFileName("One Piece - Episodio 01 [1080p].mp4")
	if ep != "01" || q != "1080p" {
		t.Errorf("ep=%q q=%q, want 01/1080p", ep, q)
	}
	ep, q = parseDownloadFileName("Naruto - Episodio 12 [720p].mp4")
	if ep != "12" || q != "720p" {
		t.Errorf("ep=%q q=%q, want 12/720p", ep, q)
	}
	// Formato non riconosciuto
	ep, q = parseDownloadFileName("video casuale.mkv")
	if ep != "" || q != "" {
		t.Errorf("formato non riconosciuto dovrebbe restituire vuoti, ep=%q q=%q", ep, q)
	}
	ep, q = parseDownloadFileName("One Piece - Episodio 01 [1080p].mkv")
	if ep != "01" || q != "1080p" {
		t.Errorf("estensione mkv: ep=%q q=%q", ep, q)
	}
}

func TestValidateDownloadDir(t *testing.T) {
	if err := ValidateDownloadDir(""); err == nil {
		t.Error("directory vuota dovrebbe essere invalida")
	}
	if err := ValidateDownloadDir(filepath.Join(t.TempDir(), "inesistente")); err == nil {
		t.Error("directory inesistente dovrebbe essere invalida")
	}
	// Un file non è una directory
	f := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDownloadDir(f); err == nil {
		t.Error("un file non è una directory valida")
	}
	// Directory valida e scrivibile
	dir := t.TempDir()
	if err := ValidateDownloadDir(dir); err != nil {
		t.Errorf("directory valida non dovrebbe dare errore: %v", err)
	}
}

func TestGetDesktopDirNonEmpty(t *testing.T) {
	d := GetDesktopDir()
	if d == "" {
		t.Error("GetDesktopDir() non dovrebbe restituire stringa vuota")
	}
}

func TestPresetNoneExists(t *testing.T) {
	p := GetPresetByID(0)
	if p == nil {
		t.Fatal("preset NONE/RAW (id 0) non trovato")
	}
	if p.Name != "NONE / RAW" {
		t.Errorf("nome = %q, want NONE / RAW", p.Name)
	}
	if len(p.ShaderFiles) != 0 {
		t.Errorf("ShaderFiles = %v, want vuoto", p.ShaderFiles)
	}
}

func TestExtFromURL(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"https://example.com/video.mp4", "mp4"},
		{"https://example.com/video.mp4?token=abc", "mp4"},
		{"https://example.com/stream.m3u8#frag", "m3u8"},
		{"https://example.com/clip.mkv", "mkv"},
		{"https://example.com/noext", "mp4"},
		{"https://example.com/", "mp4"},
		{"", "mp4"},
	}
	for _, tt := range tests {
		if got := extFromURL(tt.in); got != tt.want {
			t.Errorf("extFromURL(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestDownloadResumeFromPartial(t *testing.T) {
	full := []byte("0123456789abcdefghij") // 20 byte
	dir := t.TempDir()
	dest := filepath.Join(dir, "resume.mp4")

	// Pre-popola il file con i primi 5 byte (simula un download parziale precedente).
	if err := os.WriteFile(dest, full[:5], 0o644); err != nil {
		t.Fatal(err)
	}

	var rangeRequested bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rng := r.Header.Get("Range"); rng != "" {
			rangeRequested = true
			startStr := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")[0]
			start, err := strconv.ParseInt(startStr, 10, 64)
			if err != nil {
				http.Error(w, "bad range", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(full)-1, len(full)))
			w.Header().Set("Content-Length", strconv.Itoa(len(full)-int(start)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(full[start:])
			return
		}
		// Senza Range: restituisce tutto (caso primo tentativo da 0)
		w.Header().Set("Content-Length", strconv.Itoa(len(full)))
		_, _ = w.Write(full)
	}))
	defer srv.Close()

	mgr := NewDownloadManager(dir)
	err := downloadFileOnce(context.Background(), mgr.httpClient, srv.URL, dest, func(_, _ int64) {}, 5)
	if err != nil {
		t.Fatalf("downloadFileOnce con resume fallito: %v", err)
	}
	if !rangeRequested {
		t.Error("nessun header Range inviato: il resume non è stato richiesto")
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(full) {
		t.Errorf("file risultante = %q, want %q", string(got), string(full))
	}
}

// TestDownloadKeepsPartialOnFailure verifica che quando il download fallisce
// il file temporaneo .downloading rimanga sul disco (per permettere il resume
// al prossimo avvio) invece di essere cancellato.
func TestDownloadKeepsPartialOnFailure(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "fallito.mp4.downloading")

	// Simula un download parziale precedente: 100 byte già scaricati.
	partial := bytes.Repeat([]byte("a"), 100)
	if err := os.WriteFile(dest, partial, 0o644); err != nil {
		t.Fatal(err)
	}

	// Server risponde sempre 503 (errore temporaneo, retryabile).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "errore simulato", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	mgr := NewDownloadManager(dir)
	err := downloadFile(context.Background(), mgr.httpClient, srv.URL, dest, func(_, _ int64) {}, 1, 10*time.Millisecond)
	if err == nil {
		t.Fatal("downloadFile dovrebbe fallire con server che risponde 503")
	}

	// Il file .downloading deve esistere ancora con gli stessi 100 byte
	// (non è stato né troncato né rimosso).
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatalf("file temporaneo .downloading rimosso o modificato dopo fallimento: %v", err)
	}
	if info.IsDir() {
		t.Error("dest è una directory, voleva un file")
	}
	if info.Size() != 100 {
		t.Errorf("dimensione file parziale = %d, want 100 (non modificato dal fallimento)", info.Size())
	}
}

func TestDownloadRetryOnTemporaryFailure(t *testing.T) {
	contents := []byte("contenuto di prova per il retry")

	var attempts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 3 {
			http.Error(w, "temporaneamente non disponibile", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", strconv.Itoa(len(contents)))
		_, _ = w.Write(contents)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "prova.mp4")
	mgr := NewDownloadManager(dir)

	err := downloadFile(context.Background(), mgr.httpClient, srv.URL, dest, func(_, _ int64) {}, 2, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("download dopo retry fallito: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("tentativi = %d, want 3 (2 falliti + 1 riuscito)", attempts)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(contents) {
		t.Error("contenuto scaricato non corrisponde")
	}
}

func TestGroupedDownloadFiles(t *testing.T) {
	root := t.TempDir()
	// Anime 1 con due episodi
	a1 := filepath.Join(root, "Anime 1")
	if err := os.MkdirAll(a1, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Anime 1 - Episodio 01 [1080p].mp4", "Anime 1 - Episodio 02 [720p].mp4"} {
		if err := os.WriteFile(filepath.Join(a1, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Anime 2 con un episodio
	a2 := filepath.Join(root, "Anime 2")
	if err := os.MkdirAll(a2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a2, "Anime 2 - Episodio 01 [480p].mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// File nello root (non in sottocartella) va ignorato
	if err := os.WriteFile(filepath.Join(root, "solo.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	g, err := groupedDownloadFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(g["Anime 1"]) != 2 {
		t.Errorf("Anime 1: %d file, want 2", len(g["Anime 1"]))
	}
	if len(g["Anime 2"]) != 1 {
		t.Errorf("Anime 2: %d file, want 1", len(g["Anime 2"]))
	}
	if _, ok := g["root"]; ok {
		t.Error("lo root non dovrebbe essere un anime")
	}
	// Ordine alfabetico
	keys := sortedKeys(g)
	if len(keys) != 2 || keys[0] != "Anime 1" || keys[1] != "Anime 2" {
		t.Errorf("chiavi ordinate = %v, want [Anime 1 Anime 2]", keys)
	}
}
