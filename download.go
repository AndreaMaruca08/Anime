package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// OutputExtension è l'estensione del file prodotto dal rendering mpv (codifica).
const OutputExtension = "mp4"

// DownloadPhase identifica la fase corrente del processo di download/rendering.
type DownloadPhase int

const (
	PhaseIdle DownloadPhase = iota
	PhaseDownloading
	PhaseRendering
	PhaseFinalizing
	PhaseDone
	PhaseError
	PhaseCancelled
)

func (p DownloadPhase) String() string {
	switch p {
	case PhaseDownloading:
		return "Download"
	case PhaseRendering:
		return "Rendering shader"
	case PhaseFinalizing:
		return "Finalizzazione"
	case PhaseDone:
		return "Completato"
	case PhaseError:
		return "Errore"
	case PhaseCancelled:
		return "Annullato"
	}
	return "Inattivo"
}

// ProgressInfo riporta lo stato di avanzamento di una fase. Percent è nil
// quando la fase non consente una percentuale attendibile (indicatore indeterminato).
type ProgressInfo struct {
	Phase           DownloadPhase
	Percent         *float64
	Message         string
	BytesDownloaded int64
	TotalBytes      int64
	Err             error
}

// ProgressFunc è invocato a ogni aggiornamento di avanzamento.
type ProgressFunc func(ProgressInfo)

// DownloadManager gestisce download, rendering (applicazione shader) e salvataggio.
// È separato dalla UI: non conosce termbox e accetta un callback di avanzamento.
type DownloadManager struct {
	httpClient  *http.Client
	downloadDir string
	// maxRetries è il numero massimo di tentativi aggiuntivi dopo un errore temporaneo.
	maxRetries int
	// retryDelay è il ritardo base tra un tentativo e il successivo (backoff esponenziale).
	retryDelay time.Duration
}

func NewDownloadManager(downloadDir string) *DownloadManager {
	return &DownloadManager{
		httpClient:  &http.Client{Timeout: 60 * time.Second},
		downloadDir: downloadDir,
		maxRetries:  3,
		retryDelay:  2 * time.Second,
	}
}

// httpStatusError rappresenta un errore HTTP con codice di stato, usato per
// decidere se un tentativo di download va ripetuto.
type httpStatusError struct {
	code int
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("download fallito (status %d)", e.code)
}

// IsRetryable segnala se l'errore HTTP può essere risolto riprovando.
func (e *httpStatusError) IsRetryable() bool {
	switch e.code {
	case 408, 429, 500, 502, 503, 504:
		return true
	}
	return false
}

// isRetryable restituisce true se l'errore è temporaneo e il download può
// essere riprovato automaticamente.
func isRetryable(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true // timeout del client: si riprova
	}
	var se *httpStatusError
	if errors.As(err, &se) {
		return se.IsRetryable()
	}
	// Errori di rete generici (connessione rifiutata, reset, timeout, ecc.)
	// vengono considerati retryabili.
	return true
}

// Download scarica il video da streamURL nella qualità prescelta, applica lo shader
// tramite mpv (sistema di rendering già presente) e salva il file finale.
// Restituisce il percorso del file finale. In caso di fallimento non lascia file
// temporanei e non segnala completamento.
func (m *DownloadManager) Download(ctx context.Context, streamURL, animeName, episodeNum string, preset *QualityPreset, shaderDir string, renderRes RenderResolution, onProgress ProgressFunc) (string, error) {
	send := func(p ProgressInfo) {
		if onProgress != nil {
			onProgress(p)
		}
	}

	// 1. Directory di destinazione (personalizzata se valida, altrimenti Desktop).
	baseDir := m.downloadDir
	if err := ValidateDownloadDir(baseDir); err != nil {
		baseDir = GetDesktopDir()
		send(ProgressInfo{Phase: PhaseError, Message: fmt.Sprintf("Directory non valida (%v), uso Desktop: %s", err, baseDir)})
	}

	// 2. Sottocartella per anime.
	animeFolder := sanitizeName(animeName)
	if animeFolder == "" {
		animeFolder = "Anime"
	}
	animeDir := filepath.Join(baseDir, animeFolder)
	if err := os.MkdirAll(animeDir, 0o755); err != nil {
		return "", fmt.Errorf("impossibile creare la cartella anime: %w", err)
	}

	// 3. Nome file: Anime - Episodio NN [Qualita].<ext>
	// Per il preset NONE/RAW l'estensione è quella dello stream sorgente;
	// per gli altri preset è l'mp4 prodotto dal rendering mpv.
	ext := OutputExtension
	if len(preset.ShaderFiles) == 0 {
		ext = extFromURL(streamURL)
	}
	// Sia il nome anime che l'etichetta qualità vengono sanificati (i preset
	// possono contenere caratteri come "/" che sono separatori di percorso).
	qualityLabel := sanitizeName(preset.Name)
	baseName := fmt.Sprintf("%s - Episodio %s [%s]", sanitizeName(animeName), episodeNum, qualityLabel)
	finalPath := uniqueFilePath(animeDir, baseName, ext)

	// 4. File temporaneo per il download (stessa cartella per rename atomico rapido).
	// Il file .downloading viene rimosso solo quando il file finale è stato
	// creato con successo. Se il download/rendering fallisce, il file parziale
	// resta sul disco così al prossimo avvio si può riprendere da dove si era
	// interrotto (resume tramite HTTP Range).
	tempPath := finalPath + ".downloading"

	// removeTemp rimuove il file temporaneo solo se esiste (usa dopo successo).
	removeTemp := func() {
		_ = os.Remove(tempPath)
	}

	// Fase 1: Download
	send(ProgressInfo{Phase: PhaseDownloading, Message: "Avvio download...", Percent: nil})
	if err := downloadFile(ctx, m.httpClient, streamURL, tempPath, func(downloaded, total int64) {
		var pct *float64
		if total > 0 {
			v := float64(downloaded) / float64(total) * 100
			pct = &v
		}
		send(ProgressInfo{Phase: PhaseDownloading, Message: "Download in corso...", Percent: pct, BytesDownloaded: downloaded, TotalBytes: total})
	}, m.maxRetries, m.retryDelay); err != nil {
		// Lasciamo tempPath sul disco: al prossimo avvio il resume lo ritroverà.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			send(ProgressInfo{Phase: PhaseCancelled, Message: "Download annullato. File parziale conservato per riprendere dopo."})
			return "", err
		}
		send(ProgressInfo{Phase: PhaseError, Message: fmt.Sprintf("Download fallito: %v. File parziale conservato per riprendere dopo.", err)})
		return "", err
	}
	send(ProgressInfo{Phase: PhaseDownloading, Message: "Download completato.", Percent: ptrFloat64(100)})

	// Fase 2: Rendering / applicazione shader.
	// Se il preset è NONE/RAW (nessuna shader) si salva il file grezzo direttamente,
	// senza passare da mpv e senza usare la GPU.
	if len(preset.ShaderFiles) > 0 {
		send(ProgressInfo{Phase: PhaseRendering, Message: "Applicazione shader in corso...", Percent: nil})
		if err := renderWithShader(ctx, tempPath, finalPath, preset, shaderDir, renderRes, send); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				send(ProgressInfo{Phase: PhaseCancelled, Message: "Rendering annullato. File parziale conservato per riprendere dopo."})
				return "", err
			}
			// Fallback: il download è riuscito, il rendering no.
			// Salviamo comunque il file grezzo scaricato così l'utente
			// può applicare le shader in un secondo momento.
			send(ProgressInfo{Phase: PhaseRendering, Message: fmt.Sprintf("Rendering fallito (%v), salvo il file grezzo (shader non applicate).", err), Percent: nil})
			if moveErr := os.Rename(tempPath, finalPath); moveErr != nil {
				_ = os.Remove(finalPath)
				return "", fmt.Errorf("rendering fallito (%v) e salvataggio grezzo fallito (%v)", err, moveErr)
			}
			send(ProgressInfo{Phase: PhaseDone, Message: "Salvato file grezzo (shader non applicate).", Percent: ptrFloat64(100)})
			return finalPath, nil
		}
		// Rendering riuscito: rimuovi il temp (mpv lo ha letto, non più necessario).
		removeTemp()
	} else {
		send(ProgressInfo{Phase: PhaseRendering, Message: "Nessuna elaborazione (file grezzo).", Percent: ptrFloat64(100)})
		if err := os.Rename(tempPath, finalPath); err != nil {
			_ = os.Remove(finalPath)
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				send(ProgressInfo{Phase: PhaseCancelled, Message: "Salvataggio annullato"})
				return "", err
			}
			send(ProgressInfo{Phase: PhaseError, Message: fmt.Sprintf("Spostamento file grezzo fallito: %v", err)})
			return "", err
		}
		// tempPath rinominato in finalPath, non esiste più.
	}

	// Fase 3: Finalizzazione.
	send(ProgressInfo{Phase: PhaseFinalizing, Message: "File salvato.", Percent: ptrFloat64(100)})
	send(ProgressInfo{Phase: PhaseDone, Message: "Download e rendering completati.", Percent: ptrFloat64(100)})
	return finalPath, nil
}

// downloadFile scarica url in dest reportando l'avanzamento reale.
// In caso di errore temporaneo (rete, timeout, HTTP 5xx, 429, 408) riprova
// automaticamente con backoff esponenziale. Se esiste già un file temporaneo
// (tentativo precedente interrotto), riprende da dove era rimasto usando
// l'header HTTP Range, senza perdere il progresso già scaricato.
func downloadFile(ctx context.Context, client *http.Client, url, dest string, onProgress func(downloaded, total int64), maxRetries int, retryDelay time.Duration) error {
	var lastErr error
	var resumeFrom int64

	// Se esiste già un file temporaneo, proviamo a riprenderlo.
	if info, err := os.Stat(dest); err == nil && !info.IsDir() {
		resumeFrom = info.Size()
	}

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			wait := retryDelay * time.Duration(attempt)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			// Aggiorna resumeFrom se il file è cambiato nel frattempo.
			if info, err := os.Stat(dest); err == nil && !info.IsDir() {
				resumeFrom = info.Size()
			}
		}
		err := downloadFileOnce(ctx, client, url, dest, onProgress, resumeFrom)
		if err == nil {
			return nil
		}
		lastErr = err
		if errors.Is(err, context.Canceled) {
			return err
		}
		if !isRetryable(err) {
			return err
		}
		// Al prossimo tentativo, resumeFrom verrà riesaminato dal file su disco.
	}
	return lastErr
}

// downloadFileOnce esegue un singolo tentativo di download.
// resumeFrom è il numero di byte già presenti sul disco (0 se si parte da zero).
func downloadFileOnce(ctx context.Context, client *http.Client, url, dest string, onProgress func(downloaded, total int64), resumeFrom int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if resumeFrom > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", resumeFrom))
	}

	resp, err := client.Do(req)
	if err != nil {
		return err // errore di rete/timeout: retryabile
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		// Se avevamo chiesto un Range ma il server ha ignorato la richiesta
		// (risponde 200 invece di 206), ricominciamo da zero troncando.
		if resumeFrom > 0 {
			resumeFrom = 0
		}
	case http.StatusPartialContent:
		// Resume supportato: continuiamo da resumeFrom.
	default:
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return &httpStatusError{code: resp.StatusCode}
		}
	}

	// Apertura file: append se riprendiamo, altrimenti crea/trunca.
	var f *os.File
	if resumeFrom > 0 {
		f, err = os.OpenFile(dest, os.O_APPEND|os.O_WRONLY, 0o644)
	} else {
		f, err = os.Create(dest)
		resumeFrom = 0
	}
	if err != nil {
		return err
	}
	defer f.Close()

	// Calcolo del totale per la percentuale.
	total := resp.ContentLength
	if resumeFrom > 0 && resp.StatusCode == http.StatusPartialContent {
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			// Formato: "bytes <start>-<end>/<totale>"
			if parts := strings.Split(cr, "/"); len(parts) == 2 {
				if t, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64); err == nil {
					total = t
				}
			}
		}
		if total <= 0 {
			total = resumeFrom + resp.ContentLength
		}
	}

	var downloaded int64
	lastUpdate := time.Now()
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			downloaded += int64(n)
			if time.Since(lastUpdate) > 150*time.Millisecond {
				onProgress(resumeFrom+downloaded, total)
				lastUpdate = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	onProgress(resumeFrom+downloaded, total)
	return nil
}

// renderWithShader applica le shader del preset al file scaricato usando mpv
// e scrive il file di output.
//
// NON usare --vo=gpu in encoding: l'opzione -o attiva il profilo interno
// "encoding" di mpv, che impone vo=lavc e force-window=no. Con --vo=gpu il
// VO cerca comunque di aprirsi (su macOS/Vulkan richiede una surface/finestra,
// impossibile in encoding senza display) e fallisce con
// "Error opening/initializing the selected video_out": mpv produce un MP4 con
// solo audio, "[encode] video: encoded 0 bytes", ma esce con codice 0.
// Le shader GLSL (Anime4K) vanno invece applicate con --vf=gpu: il filtro
// crea un contesto GPU offscreen (Vulkan/OpenGL), esegue la catena shader sui
// frame e li passa al VO lavc che li codifica. Per impostazione predefinita
// la risoluzione di output è quella del sorgente; con Render2K/Render4K il
// filtro riceve w/h proporzionati al box 2560x1440 / 3840x2160, come a
// schermo intero su un display di quella classe.
// Se il filtro gpu non è disponibile, scatta il fallback raw in Download().
func renderWithShader(ctx context.Context, input, output string, preset *QualityPreset, shaderDir string, renderRes RenderResolution, onProgress ProgressFunc) error {
	shaders := make([]string, len(preset.ShaderFiles))
	for i, file := range preset.ShaderFiles {
		if shaderDir != "" {
			shaders[i] = filepath.Join(shaderDir, file)
		} else {
			shaders[i] = "~~/shaders/" + file
		}
	}

	// Risoluzione di rendering: con un target 2K/4K, --vf=gpu=w:h fa
	// comportare la catena shader come in riproduzione a schermo intero su un
	// display di quella classe (le condizioni OUTPUT dei preset Anime4K
	// misurano il target). Senza w/h il target è la risoluzione sorgente.
	vfArg := "--vf=gpu"
	if renderRes != RenderSource {
		if targetW, targetH, ok := renderRes.box(); ok {
			if srcW, srcH, err := probeVideoDimensions(ctx, input); err == nil {
				tw, th := fitDimensions(srcW, srcH, targetW, targetH)
				vfArg = fmt.Sprintf("--vf=gpu=w=%d:h=%d", tw, th)
				if onProgress != nil {
					onProgress(ProgressInfo{Phase: PhaseRendering, Percent: nil,
						Message: fmt.Sprintf("Rendering a %s: %dx%d → %dx%d...", renderRes, srcW, srcH, tw, th)})
				}
			} else if onProgress != nil {
				onProgress(ProgressInfo{Phase: PhaseRendering, Percent: nil,
					Message: fmt.Sprintf("Impossibile rilevare la risoluzione sorgente (%v): rendering a risoluzione sorgente.", err)})
			}
		}
	}

	args := []string{
		"--no-config",
		vfArg, // shader nel filtro video (contesto GPU offscreen), non nel VO: vedi nota sopra
		"--glsl-shaders=" + strings.Join(shaders, string(os.PathListSeparator)),
		"--ovc=libx264",
		"-o", output,
		input,
	}
	cmd := exec.CommandContext(ctx, "mpv", args...)
	// mpv scrive log e avanzamento encode su stdout (stderr resta vuoto).
	// NON inoltrare stdout al terminale: con una pipe mpv non può aggiornare
	// la riga in place con \r e stampa ogni status su una riga nuova,
	// inondando il terminale. Catturiamo l'output (serve anche a rilevare i
	// fallimenti silenziosi: mpv esce 0 anche se non codifica alcun video) e
	// trasformiamo gli status "AV: .. (21%) {41.8min 8.1fps ..}" in progress.
	statusWriter := &mpvStatusWriter{onProgress: onProgress}
	cmd.Stdout = statusWriter
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mpv encoding failed: %w", err)
	}
	out := statusWriter.captured.String() + stderrBuf.String()
	for _, marker := range []string{
		"Error opening/initializing the selected video_out",
		"Video: no video",
		"[encode] video: encoded 0 bytes",
		"failed to initialize",
	} {
		if strings.Contains(out, marker) {
			return fmt.Errorf("rendering video fallito (%s)", marker)
		}
	}
	// Ultima rete di sicurezza: un output senza dimensioni non è un video.
	if info, err := os.Stat(output); err != nil || info.Size() == 0 {
		return fmt.Errorf("file di output assente o vuoto dopo il rendering")
	}
	return nil
}

// RenderResolution è la risoluzione target scelta per il rendering del
// download: sorgente (nessun upscale), oppure adattata a un box 2K/4K
// mantenendo le proporzioni, come a schermo intero su quei display.
type RenderResolution int

const (
	RenderSource RenderResolution = iota
	Render2K
	Render4K
)

func (r RenderResolution) String() string {
	switch r {
	case Render2K:
		return "2K"
	case Render4K:
		return "4K"
	}
	return "sorgente"
}

// box restituisce la dimensione massima (larghezza x altezza) del target.
func (r RenderResolution) box() (int, int, bool) {
	switch r {
	case Render2K:
		return 2560, 1440, true
	case Render4K:
		return 3840, 2160, true
	}
	return 0, 0, false
}

// fitDimensions scala (srcW x srcH) per stare nel box maxW x maxH mantenendo
// le proporzioni, con dimensioni pari (richieste da yuv420p/h264).
func fitDimensions(srcW, srcH, maxW, maxH int) (int, int) {
	if srcW <= 0 || srcH <= 0 {
		return maxW, maxH
	}
	scale := math.Min(float64(maxW)/float64(srcW), float64(maxH)/float64(srcH))
	w := int(float64(srcW)*scale + 0.5)
	h := int(float64(srcH)*scale + 0.5)
	w = w / 2 * 2
	h = h / 2 * 2
	if w < 2 {
		w = 2
	}
	if h < 2 {
		h = 2
	}
	return w, h
}

var (
	probeCSVRe   = regexp.MustCompile(`(?m)^(\d+),(\d+)$`)
	probeMpvRe   = regexp.MustCompile(`PROBE (\d+)x(\d+)`)
	probeMpvLine = "PROBE ${width}x${height}"
)

// probeVideoDimensions rileva larghezza e altezza del primo stream video:
// prova ffprobe, poi mpv stesso (nessuna dipendenza obbligatoria nuova).
func probeVideoDimensions(ctx context.Context, input string) (int, int, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if ffprobe, err := exec.LookPath("ffprobe"); err == nil {
		out, err := exec.CommandContext(probeCtx, ffprobe, "-v", "error",
			"-select_streams", "v:0", "-show_entries", "stream=width,height",
			"-of", "csv=p=0", input).Output()
		if err == nil {
			if m := probeCSVRe.FindStringSubmatch(strings.TrimSpace(string(out))); m != nil {
				w, _ := strconv.Atoi(m[1])
				h, _ := strconv.Atoi(m[2])
				if w > 0 && h > 0 {
					return w, h, nil
				}
			}
		}
	}

	out, err := exec.CommandContext(probeCtx, "mpv", "--no-config", "--vo=null",
		"--frames=1", "--term-status-msg="+probeMpvLine, input).Output()
	if err != nil {
		return 0, 0, fmt.Errorf("probe ffprobe/mpv fallito: %w", err)
	}
	matches := probeMpvRe.FindAllStringSubmatch(string(out), -1)
	if len(matches) == 0 {
		return 0, 0, fmt.Errorf("dimensioni sorgente non trovate nell'output mpv")
	}
	last := matches[len(matches)-1]
	w, _ := strconv.Atoi(last[1])
	h, _ := strconv.Atoi(last[2])
	return w, h, nil
}

// mpvStatusRe estrae percentuale e info fra parentesi graffe dalla riga di
// stato di avanzamento di mpv, es.:
// "AV: 00:05:02 / 00:23:46 (21%) A-V: -0.037 {41.8min 8.1fps 260.6MB}"
var mpvStatusRe = regexp.MustCompile(`\((\d+(?:\.\d+)?)%\)(?:[^{]*\{([^}]*)\})?`)

// mpvStatusWriter cattura lo stdout di mpv per il rilevamento dei fallimenti
// e converte le sue righe di stato in aggiornamenti di progresso, senza
// stamparle mai sul terminale (evita l'inondazione di righe ripetute).
type mpvStatusWriter struct {
	captured   bytes.Buffer
	pending    []byte // segmento non ancora terminato da \r o \n
	onProgress ProgressFunc
	lastNotify time.Time
	lastPct    int
	notified   bool
}

func (w *mpvStatusWriter) Write(p []byte) (int, error) {
	w.captured.Write(p)
	data := append(append([]byte(nil), w.pending...), p...)
	start := 0
	for i, b := range data {
		if b == '\r' || b == '\n' {
			w.parseStatus(string(data[start:i]))
			start = i + 1
		}
	}
	w.pending = append([]byte(nil), data[start:]...)
	return len(p), nil
}

func (w *mpvStatusWriter) parseStatus(segment string) {
	if w.onProgress == nil || segment == "" {
		return
	}
	m := mpvStatusRe.FindStringSubmatch(segment)
	if m == nil {
		return
	}
	pct, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return
	}
	// Throttle: al massimo un aggiornamento al secondo, salvo cambio di
	// punto percentuale intero (mpv emette status con frequenza elevata).
	now := time.Now()
	if w.notified && int(pct) == w.lastPct && now.Sub(w.lastNotify) < time.Second {
		return
	}
	w.notified = true
	w.lastPct = int(pct)
	w.lastNotify = now
	// Messaggio breve: l'etichetta di fase dice già "Rendering shader" e la
	// riga deve stare nella larghezza del terminale (con l'ETA di mpv).
	msg := "Applicazione shader in corso..."
	if m[2] != "" {
		msg = fmt.Sprintf("{%s}", m[2])
	}
	w.onProgress(ProgressInfo{Phase: PhaseRendering, Message: msg, Percent: ptrFloat64(pct)})
}

// ptrFloat64 restituisce un puntatore a float64 (utile per percentuali).
func ptrFloat64(v float64) *float64 {
	return &v
}

// sanitizeName rende un nome sicuro per filesystem/cartelle (cross-platform).
var invalidFilenameChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

var reservedNames = []string{
	"CON", "PRN", "AUX", "NUL",
	"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
	"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
}

func sanitizeName(name string) string {
	s := invalidFilenameChars.ReplaceAllString(name, "_")
	s = strings.TrimSpace(s)
	s = strings.Trim(s, ". ")
	if s == "" || s == "." || s == ".." {
		return "_"
	}
	upper := strings.ToUpper(s)
	for _, r := range reservedNames {
		if upper == r || strings.HasPrefix(upper, r+".") {
			s = "_" + s
			break
		}
	}
	return s
}

// uniqueFilePath restituisce un percorso che non sovrascrive file esistenti.
// Se baseName.ext esiste, aggiunge " (1)", " (2)", ... prima dell'estensione.
func uniqueFilePath(dir, baseName, ext string) string {
	candidate := filepath.Join(dir, baseName+"."+ext)
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return candidate
	}
	for i := 1; i <= 999; i++ {
		candidate = filepath.Join(dir, fmt.Sprintf("%s (%d).%s", baseName, i, ext))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%d.%s", baseName, time.Now().UnixNano(), ext))
}

// extFromURL deduce l'estensione del file da un URL di stream (ignora query string).
// Ritorna OutputExtension se non riconosce un'estensione valida.
func extFromURL(u string) string {
	u = strings.Split(u, "?")[0]
	u = strings.Split(u, "#")[0]
	if dot := strings.LastIndex(u, "."); dot >= 0 && dot < len(u)-1 {
		ext := strings.ToLower(u[dot+1:])
		switch ext {
		case "mp4", "m3u8", "ts", "mkv", "webm", "flv", "avi":
			return ext
		}
	}
	return OutputExtension
}

// downloadFileRe parse i nomi generati da questo programma:
// "Anime - Episodio NN [Qualita].ext"
var downloadFileRe = regexp.MustCompile(`^(.+) - Episodio (.+?) \[([^\]]+)\]\.([a-zA-Z0-9]+)$`)

// parseDownloadFileName estrae episodio e qualità dal nome file.
// Restituisce stringhe vuote se il nome non segue il formato atteso.
func parseDownloadFileName(name string) (episode, quality string) {
	m := downloadFileRe.FindStringSubmatch(name)
	if len(m) < 4 {
		return "", ""
	}
	return m[2], m[3]
}

// groupedDownloadFiles elenca i file scaricati organizzati per anime (sottocartelle).
// Legge il filesystem al volo (nessuno stato in memoria).
func groupedDownloadFiles(downloadDir string) (map[string][]string, error) {
	entries, err := os.ReadDir(downloadDir)
	if err != nil {
		return nil, err
	}
	result := map[string][]string{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		animeDir := filepath.Join(downloadDir, e.Name())
		files, err := os.ReadDir(animeDir)
		if err != nil {
			continue
		}
		var names []string
		for _, f := range files {
			if f.IsDir() {
				continue
			}
			names = append(names, f.Name())
		}
		sort.Strings(names)
		result[e.Name()] = names
	}
	return result, nil
}
