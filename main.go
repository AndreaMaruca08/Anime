package main

import (
	"UpscalerCLI/streaming"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func main() {
	if _, err := exec.LookPath("mpv"); err != nil {
		fmt.Println("Errore: 'mpv' non è installato o non è presente nel PATH di sistema.")
		return
	}

	if len(os.Args) < 2 {
		fmt.Println("Uso: anime <video/url> <qualità>")
		fmt.Println("Usa 'anime -player' per avviare la modalità player interattivo.")
		fmt.Println("Usa 'anime help' per maggiori informazioni.")
		return
	}

	first := strings.ToLower(strings.Trim(os.Args[1], " "))

	if first == "-player" {
		handlePlayer()
		return
	}

	if strings.Contains(first, "help") {
		help()
		return
	}

	if first == "-render" {
		renderLocalFile()
		return
	}

	if len(os.Args) < 3 {
		fmt.Println("Uso: anime <video> <qualità>")
		fmt.Println("       anime -render <video> [qualità]")
		return
	}

	second, err := strconv.Atoi(os.Args[2])
	if err != nil {
		fmt.Println("Il secondo parametro deve essere un intero.")
		return
	}

	// Nota: usare os.Args[1] grezzo, non "first" (minuscolo): un percorso
	// con maiuscole verrebbe distrutto su filesystem case-sensitive.
	play(os.Args[1], second)
}

// renderLocalFile implementa "anime -render <video> [qualità] [risoluzione]":
// codifica il file locale con le shader del preset in un nuovo file (stessa
// pipeline del download), invece di riprodurlo. Risoluzione: sorgente
// (default), 2k o 4k.
func renderLocalFile() {
	maxQ := len(QualityPresets) - 1
	if len(os.Args) < 3 {
		fmt.Println("Uso: anime -render <video> [qualità] [sorgente|2k|4k]")
		fmt.Println("Codifica il file locale applicando un preset di upscaling, salvando un nuovo file.")
		fmt.Printf("Qualità disponibili: 0-%d (vedi 'anime help')\n", maxQ)
		return
	}
	video := os.Args[2]
	qualityNum := 1 // preset predefinito
	if len(os.Args) >= 4 {
		q, err := strconv.Atoi(os.Args[3])
		if err != nil {
			fmt.Printf("La qualità deve essere un intero da 0 a %d.\n", maxQ)
			return
		}
		qualityNum = q
	}
	renderRes := RenderSource
	if len(os.Args) >= 5 {
		switch strings.ToLower(os.Args[4]) {
		case "2k":
			renderRes = Render2K
		case "4k":
			renderRes = Render4K
		case "sorgente", "source":
			renderRes = RenderSource
		default:
			fmt.Println("Risoluzione non valida: usa sorgente, 2k o 4k.")
			return
		}
	}
	info, err := os.Stat(video)
	if err != nil || info.IsDir() {
		fmt.Printf("File non trovato: %s\n", video)
		return
	}
	preset := GetPresetByID(qualityNum)
	if preset == nil {
		fmt.Printf("Qualità non valida. Seleziona un valore da 0 a %d.\n", maxQ)
		return
	}

	base := strings.TrimSuffix(filepath.Base(video), filepath.Ext(video))
	baseName := fmt.Sprintf("%s [render %s]", base, sanitizeName(preset.Name))
	output := uniqueFilePath(filepath.Dir(video), baseName, OutputExtension)

	fmt.Printf("▶  -render — Video: %s\n", video)
	fmt.Printf("   Preset: [%d] %s — Risoluzione rendering: %s\n", preset.ID, preset.Name, renderRes)
	fmt.Printf("   Output: %s\n", output)

	shaderDir, err := ensureShaders()
	if err != nil {
		fmt.Printf("Attenzione: impossibile caricare gli shader interni (%v). Non applicati.\n", err)
		return
	}

	ctx := context.Background()
	if len(preset.ShaderFiles) == 0 {
		// Preset RAW: nessuna shader da applicare, copia il file cos'è.
		if err := copyFile(video, output); err != nil {
			fmt.Printf("✗  Copia fallita: %v\n", err)
			return
		}
		fmt.Printf("✓  Salvato in: %s (preset RAW, nessuna elaborazione)\n", output)
		return
	}

	err = renderWithShader(ctx, video, output, preset, shaderDir, renderRes, func(pi ProgressInfo) {
		renderTerminalProgress(pi)
	})
	fmt.Println() // chiude la riga di progresso
	if err != nil {
		_ = os.Remove(output) // non lasciare un file di output parziale/audio-only
		fmt.Printf("✗  Rendering fallito: %v\n", err)
		return
	}
	fmt.Printf("✓  Salvato in: %s\n", output)
}

// copyFile copia src in dst (usato dal preset RAW di -render).
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func help() {
	var sb strings.Builder
	sb.WriteString("Uso:\n")
	sb.WriteString(WrapIn("--Puoi anche cercare e vedere direttamente da qui anime senza scaricarli, aggiungi il flag : '-player' --", Green))
	sb.WriteString("\n  anime <percorso_video / url con file diretto> <qualità>\n")
	sb.WriteString("  anime -render <percorso_video> [qualità] [sorgente|2k|4k]   # codifica il file locale con le shader in un nuovo file\n\nQualità disponibili (0-9):\n")
	for _, p := range QualityPresets {
		sb.WriteString(fmt.Sprintf("  %d - %-32s (%s)\n", p.ID, p.Name, p.Description))
	}
	fmt.Print(sb.String())
}

func play(url string, qualityNum int) {
	preset := GetPresetByID(qualityNum)
	if preset == nil {
		fmt.Printf("Qualità non valida. Seleziona un valore da 0 a %d.\n", len(QualityPresets)-1)
		return
	}

	shaderDir, err := ensureShaders()
	if err != nil {
		fmt.Printf("Attenzione: impossibile caricare gli shader interni (%v). Verranno usati quelli di default di mpv se disponibili.\n", err)
	}

	resolveShader := func(name string) string {
		if shaderDir != "" {
			return getShaderPath(shaderDir, name)
		}
		return "~~/shaders/" + name
	}

	shaders := make([]string, len(preset.ShaderFiles))
	for i, file := range preset.ShaderFiles {
		shaders[i] = resolveShader(file)
	}

	fmt.Printf("Video:   %s\n", url)
	fmt.Printf("Qualità: [%d] %s (%s)\n", preset.ID, preset.Name, preset.Description)

	mpvArgs := []string{
		url,
	}
	if len(shaders) > 0 {
		mpvArgs = append(mpvArgs, "--glsl-shaders="+strings.Join(shaders, string(os.PathListSeparator)))
	}

	// Header HTTP richiesti da VixCloud / vix-content / AnimeUnity
	if strings.Contains(url, "vixcloud") || strings.Contains(url, "vix-content") || strings.Contains(url, "animeunity") {
		mpvArgs = append(mpvArgs,
			"--referrer=https://vixcloud.cc/",
			"--user-agent=Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.0.1 Safari/605.1.15",
		)
	} else {
		mpvArgs = append(mpvArgs,
			"--user-agent=Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.0.1 Safari/605.1.15",
		)
	}

	cmd := exec.Command(
		"mpv",
		mpvArgs...,
	)

	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	err = cmd.Run()
	if err != nil {
		fmt.Println("Errore durante l'esecuzione di mpv:", err)
		return
	}
}

func handlePlayer() {
	configs, err := LoadConfig()
	if err != nil {
		fmt.Println("Attenzione: impossibile caricare la configurazione. Verrà usata quella predefinita.")
		configs = DefaultConfig()
	}

	provider := getProviderByConfig(configs)

	player := NewPlayerTUI(provider, configs)
	player.Run()
}

func getProviderByConfig(config *Config) streaming.Provider {
	switch config.Preference {

	case "animeunity":
		return streaming.NewAnimeUnityClient()
	default:
		return streaming.NewAnimeWorldClient()
	}
}
