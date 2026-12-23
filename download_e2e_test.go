package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestDownloadRenderPipelineE2E verifica l'intera pipeline download -> rendering
// mpv (applicazione shader) -> salvataggio, senza dipendere da siti di streaming esterni.
func TestDownloadRenderPipelineE2E(t *testing.T) {
	videoPath, err := createTestVideo(t.TempDir())
	if err != nil {
		t.Skipf("impossibile creare video di test (ffmpeg richiesto): %v", err)
	}

	// Serve il video come se fosse lo stream URL risolto dal provider.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, videoPath)
	}))
	defer srv.Close()

	shaderDir, err := ensureShaders()
	if err != nil {
		t.Fatalf("ensureShaders: %v", err)
	}

	preset := GetPresetByID(1)
	if preset == nil {
		t.Fatal("preset 1 non trovato")
	}

	downloadDir := t.TempDir()
	mgr := NewDownloadManager(downloadDir)

	ctx := context.Background()
	finalPath, err := mgr.Download(ctx, srv.URL, "TestAnime", "01", preset, shaderDir, RenderSource, func(pi ProgressInfo) {
		t.Logf("fase=%s msg=%s", pi.Phase, pi.Message)
	})
	if err != nil {
		t.Fatalf("Download fallito: %v", err)
	}

	info, err := os.Stat(finalPath)
	if err != nil {
		t.Fatalf("file finale non presente: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("file finale vuoto")
	}

	// Convenzione di nome: la "/" del preset "FAST / LOW" viene sanificata in "_".
	name := filepath.Base(finalPath)
	if name != "TestAnime - Episodio 01 [FAST _ LOW].mp4" {
		t.Errorf("nome file = %q, want %q", name, "TestAnime - Episodio 01 [FAST _ LOW].mp4")
	}

	// Il file deve essere un MP4 valido (segnatura ftyp).
	buf := make([]byte, 32)
	f, err := os.Open(finalPath)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Read(buf)
	f.Close()
	if string(buf[4:8]) != "ftyp" {
		t.Errorf("file finale non sembra mp4 (ftyp mancante): %q", string(buf))
	}

	// Il file deve contenere una traccia video: un controllo sul solo ftyp
	// passerebbe anche per un MP4 con solo audio (rendering fallito in
	// silenzio, mpv esce con codice 0 ma codifica 0 byte video).
	if ffprobe, err := exec.LookPath("ffprobe"); err == nil {
		out, err := exec.Command(ffprobe, "-v", "error", "-select_streams", "v:0",
			"-show_entries", "stream=codec_type,width,height", "-of", "csv", finalPath).Output()
		if err != nil {
			t.Fatalf("ffprobe sul file renderizzato fallito: %v", err)
		}
		if !strings.Contains(string(out), "video,") {
			t.Errorf("file renderizzato senza traccia video (ffprobe: %q)", string(out))
		} else {
			t.Logf("traccia video renderizzata: %s", strings.TrimSpace(string(out)))
		}
	}

	t.Logf("Download + rendering OK: %s (%d bytes)", finalPath, info.Size())

	// Il file temporaneo .downloading deve essere stato rimosso.
	if _, err := os.Stat(finalPath + ".downloading"); !os.IsNotExist(err) {
		t.Error("file temporaneo .downloading non rimosso")
	}

	// Nessuna sovrascrittura: stesso anime/episodio/qualita' genera un percorso diverso.
	finalPath2, err := mgr.Download(ctx, srv.URL, "TestAnime", "01", preset, shaderDir, RenderSource, func(pi ProgressInfo) {})
	if err != nil {
		t.Fatalf("secondo Download fallito: %v", err)
	}
	if finalPath2 == finalPath {
		t.Error("secondo download dovrebbe produrre un percorso diverso (no sovrascrittura)")
	}
	_ = os.Remove(finalPath2)
}

// TestDownloadRawNoneE2E verifica che con il preset NONE/RAW il file venga
// salvato grezzo (nessuna shader, nessuna GPU), byte-identico allo stream sorgente.
func TestDownloadRawNoneE2E(t *testing.T) {
	videoPath, err := createTestVideo(t.TempDir())
	if err != nil {
		t.Skipf("impossibile creare video di test (ffmpeg richiesto): %v", err)
	}

	inputBytes, err := os.ReadFile(videoPath)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, videoPath)
	}))
	defer srv.Close()

	shaderDir, err := ensureShaders()
	if err != nil {
		t.Fatalf("ensureShaders: %v", err)
	}

	preset := GetPresetByID(0)
	if preset == nil || len(preset.ShaderFiles) != 0 {
		t.Fatal("preset NONE/RAW non valido")
	}

	downloadDir := t.TempDir()
	mgr := NewDownloadManager(downloadDir)

	ctx := context.Background()
	finalPath, err := mgr.Download(ctx, srv.URL, "RawAnime", "01", preset, shaderDir, RenderSource, func(pi ProgressInfo) {})
	if err != nil {
		t.Fatalf("Download RAW fallito: %v", err)
	}

	// Estensione deve essere quella dello stream sorgente (.mp4).
	if filepath.Ext(finalPath) != ".mp4" {
		t.Errorf("estensione = %s, want .mp4", filepath.Ext(finalPath))
	}

	info, err := os.Stat(finalPath)
	if err != nil {
		t.Fatalf("file finale non presente: %v", err)
	}
	if info.Size() != int64(len(inputBytes)) {
		t.Errorf("dimensione = %d, want %d", info.Size(), len(inputBytes))
	}

	outBytes, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(outBytes) != string(inputBytes) {
		t.Error("il file RAW salvato non e' byte-identico allo stream sorgente")
	}

	t.Logf("Download RAW OK: %s (%d bytes, identico all'input)", finalPath, info.Size())

	// Nessun file temporaneo lasciato.
	if _, err := os.Stat(finalPath + ".downloading"); !os.IsNotExist(err) {
		t.Error("file temporaneo .downloading non rimosso")
	}
}

// createTestVideo genera un breve MP4 di prova con ffmpeg, se disponibile.
func createTestVideo(dir string) (string, error) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return "", err
	}
	out := filepath.Join(dir, "input.mp4")
	cmd := exec.Command("ffmpeg", "-y",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:v", "libx264", "-c:a", "aac", "-shortest",
		out,
	)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out, nil
}
