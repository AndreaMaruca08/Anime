package main

import (
	"UpscalerCLI/streaming"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

const (
	configAppName  = "Anime"
	configFileName = "settings.json"
)

// AppVersion definisce la versione corrente del binario, sovrascrivibile a build-time via -ldflags "-X main.AppVersion=..."
var AppVersion = "v1.0.0"

type Config struct {
	AppVersion         string `json:"app_version"`
	Preference         string `json:"server_preference"`
	DownloadDir        string `json:"download_dir"`
	LastEpisodeWatched LastEpisodeWatched
	SavedAnime         []streaming.Anime
}

type LastEpisodeWatched struct {
	Anime         streaming.Anime `json:"anime_from_last_episode"`
	EpisodeNumber string          `json:"last_episode_number"`
}

func DefaultConfig() *Config {
	return &Config{
		AppVersion: AppVersion,
		Preference: "default",
		SavedAnime: []streaming.Anime{},
		LastEpisodeWatched: LastEpisodeWatched{
			Anime:         streaming.Anime{},
			EpisodeNumber: "Not watched",
		},
	}
}

// GetConfigDir
// - macOS: ~/Library/Application Support/Anime
// - Windows: %APPDATA%\Anime
// - Linux: ~/.config/Anime (o $XDG_CONFIG_HOME/Anime)
func GetConfigDir() (string, error) {
	baseDir, err := os.UserConfigDir()
	if err != nil {

		home, homeErr := os.UserHomeDir()
		if homeErr != nil {
			return "", fmt.Errorf("impossibile determinare la cartella di configurazione utente: %w", err)
		}
		baseDir = filepath.Join(home, ".config")
	}

	appDir := filepath.Join(baseDir, configAppName)
	return appDir, nil
}

func GetConfigFilePath() (string, error) {
	dir, err := GetConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, configFileName), nil
}

// GetDesktopDir ritorna la cartella Desktop dell'utente in modo cross-platform:
// - macOS/Linux: ~/Desktop (rispetta XDG_DESKTOP_DIR su Linux)
// - Windows: %USERPROFILE%\Desktop
func GetDesktopDir() string {
	if runtime.GOOS == "linux" {
		if xdg := os.Getenv("XDG_DESKTOP_DIR"); xdg != "" {
			if p, err := filepath.Abs(xdg); err == nil {
				return p
			}
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return os.TempDir()
	}
	return filepath.Join(home, "Desktop")
}

// GetDownloadDir ritorna la directory da usare per i download.
// Se è stata configurata una directory personalizzata valida, la restituisce;
// altrimenti torna la cartella Desktop predefinito (nessun percorso hardcoded).
func GetDownloadDir(cfg *Config) string {
	if cfg != nil && cfg.DownloadDir != "" {
		if err := ValidateDownloadDir(cfg.DownloadDir); err == nil {
			return cfg.DownloadDir
		}
	}
	return GetDesktopDir()
}

// ValidateDownloadDir verifica che un percorso sia una directory esistente,
// accessibile e scrivibile.
func ValidateDownloadDir(path string) error {
	if path == "" {
		return errors.New("directory non specificata")
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("directory non accessibile: %w", err)
	}
	if !info.IsDir() {
		return errors.New("il percorso specificato non è una directory")
	}
	test := filepath.Join(path, ".anime-download-write-test")
	if err := os.WriteFile(test, []byte("write-test"), 0o644); err != nil {
		return fmt.Errorf("directory non scrivibile: %w", err)
	}
	_ = os.Remove(test)
	return nil
}

func LoadConfig() (*Config, error) {
	filePath, err := GetConfigFilePath()
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := DefaultConfig()
			if saveErr := SaveConfig(cfg); saveErr != nil {
				return cfg, fmt.Errorf("file di config non trovato e salvataggio default fallito: %w", saveErr)
			}
			return cfg, nil
		}
		return nil, fmt.Errorf("errore durante la lettura di %s: %w", filePath, err)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("errore nella decodifica JSON di %s: %w", filePath, err)
	}

	if cfg.AppVersion == "" || (AppVersion != "" && cfg.AppVersion != AppVersion) {
		cfg.AppVersion = AppVersion
		_ = SaveConfig(&cfg)
	}

	return &cfg, nil
}

func SaveConfig(cfg *Config) error {
	if cfg == nil {
		return errors.New("config non può essere nil")
	}

	if cfg.AppVersion == "" {
		cfg.AppVersion = AppVersion
	}

	filePath, err := GetConfigFilePath()
	if err != nil {
		return err
	}

	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("impossibile creare la cartella di configurazione %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("errore durante la serializzazione JSON della configurazione: %w", err)
	}

	if err := os.WriteFile(filePath, data, 0o644); err != nil {
		return fmt.Errorf("impossibile scrivere il file di configurazione %s: %w", filePath, err)
	}

	return nil
}
