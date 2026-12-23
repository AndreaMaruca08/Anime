package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"UpscalerCLI/streaming"
	termbox "github.com/nsf/termbox-go"
)

const (
	Red    string = "\033[31m"
	Green  string = "\033[32m"
	Yellow string = "\033[33m"
	Cyan   string = "\033[36m"
	Reset  string = "\033[0m"
)

func WrapIn(s string, fixes ...string) string {
	for _, fix := range fixes {
		s = fix + s
	}
	return s + Reset
}

var (
	colDefault = termbox.ColorDefault
	colWhite   = termbox.ColorWhite | termbox.AttrBold
	colGreen   = termbox.ColorGreen | termbox.AttrBold
	colYellow  = termbox.ColorYellow | termbox.AttrBold
	colCyan    = termbox.ColorCyan | termbox.AttrBold
	colRed     = termbox.ColorRed | termbox.AttrBold
	colBlack   = termbox.ColorBlack
	colMagenta = termbox.ColorMagenta | termbox.AttrBold
)

func tbFill(x, y, w int, ch rune, fg, bg termbox.Attribute) {
	for i := range w {
		termbox.SetCell(x+i, y, ch, fg, bg)
	}
}

func tbPrint(x, y int, fg, bg termbox.Attribute, text string) int {
	col := x
	for _, r := range text {
		termbox.SetCell(col, y, r, fg, bg)
		col++
	}
	return col
}

func tbPrintCentered(y int, fg, bg termbox.Attribute, text string) {
	w, _ := termbox.Size()
	runes := []rune(text)
	x := (w - len(runes)) / 2
	if x < 0 {
		x = 0
	}
	tbPrint(x, y, fg, bg, text)
}

func tbDrawBox(x, y, w, h int, fg, bg termbox.Attribute) {
	// top
	termbox.SetCell(x, y, '╔', fg, bg)
	tbFill(x+1, y, w-2, '═', fg, bg)
	termbox.SetCell(x+w-1, y, '╗', fg, bg)
	// bottom
	termbox.SetCell(x, y+h-1, '╚', fg, bg)
	tbFill(x+1, y+h-1, w-2, '═', fg, bg)
	termbox.SetCell(x+w-1, y+h-1, '╝', fg, bg)
	// sides
	for i := 1; i < h-1; i++ {
		termbox.SetCell(x, y+i, '║', fg, bg)
		termbox.SetCell(x+w-1, y+i, '║', fg, bg)
	}
}

func tbClear() {
	termbox.Clear(colDefault, colDefault)
}

func tbFlush() {
	termbox.Flush()
}

// screenWidth ritorna la larghezza corrente del terminale
func screenWidth() int {
	w, _ := termbox.Size()
	return w
}

// screenHeight ritorna l'altezza corrente del terminale
func screenHeight() int {
	_, h := termbox.Size()
	return h
}

var bannerLines = []string{
	"                                                                                              ",
	"               L.                                              ,;                .   G:      ",
	"               EW:        ,ft t                              f#i                ,W   E#,    :",
	"            .. E##;       t#E Ej            ..       :     .E#t                i##   E#t  .GE",
	"           ;W, E###t      t#E E#,          ,W,     .Et    i#W,                f###   E#t j#K",
	"           j##, E#fE#f     t#E E#t         t##,    ,W#t   L#D.                G####   E#GK#f  ",
	"    G###, E#t D#G    t#E E#t        L###,   j###t :K#Wfff;            .K#Ki##   EEE",
	"  :E####, E#t  f#E.  t#E E#t      .E#j##,  G#fE#t i##WLLLLt          ,W#D.,##   EEE",
	"      ;W#DG##, E#t   t#K: t#E E#t     ;WW; ##,:K#i E#t  .E#L             i##E,,i##,  E#jL#D:",
	"      j###DW##, E#t    ;#W,t#E E#t    j#E.  ##f#W,  E#t    f#E:          ;DDDDDDE##DGiE#t ,K#j",
	"     G##i,,G##, E#t     :K#D#E E#t  .D#L    ###K:   E#t     ,WW;                ,##   E#t   jD",
	"   :K#K:   L##, E#t      .E##E E#t :K#t     ##D.    E#t      .D#;               ,##   j#t     ",
	"  ;##D.    L##, ..         G#E E#t ...      #G      ..         tt               .E#    ,;     ",
	"  ,,,      .,,              fE ,;.          j                                     t           ",
	"                             ,                                                                "}

func tbDrawHeader(y int) int {
	w := screenWidth()

	// Riga superiore di confine
	tbFill(0, y, w, '═', colRed, colDefault)
	y++

	// Logo ASCII art centrato — rosso brillante
	for _, line := range bannerLines {
		runes := []rune(line)
		x := (w - len(runes)) / 2
		if x < 0 {
			x = 0
		}
		tbPrint(x, y, colRed, colDefault, line)
		y++
	}

	// Sottotitolo: descrizione a sinistra, autore a destra
	subLeft := "  ◈  4K Streaming Player"
	subRight := "by Andrea Maruca  ◈  "
	tbPrint(2, y, colMagenta, colDefault, subLeft)
	tbPrint(w-len([]rune(subRight))-1, y, colMagenta, colDefault, subRight)
	y++

	// Riga inferiore di confine
	tbFill(0, y, w, '═', colRed, colDefault)
	y++

	return y
}

// tbDrawFooter disegna una barra in fondo con i controlli disponibili
func tbDrawFooter(hints string) {
	_, h := termbox.Size()
	w := screenWidth()
	tbFill(0, h-2, w, '─', colMagenta, colDefault)
	tbPrint(2, h-1, colMagenta, colDefault, "  "+hints)
}

// tbDrawSeparator disegna una riga separatrice
func tbDrawSeparator(y int) {
	w := screenWidth()
	tbFill(0, y, w, '─', colMagenta, colDefault)
}

func readLine(x, y int, fg, bg termbox.Attribute) string {
	var buf []rune
	termbox.SetCursor(x, y)
	termbox.Flush()

	for {
		ev := termbox.PollEvent()
		switch ev.Type {
		case termbox.EventKey:
			switch ev.Key {
			case termbox.KeyEsc:
				termbox.HideCursor()
				return ""
			case termbox.KeyEnter:
				termbox.HideCursor()
				return strings.TrimSpace(string(buf))
			case termbox.KeyBackspace, termbox.KeyBackspace2:
				if len(buf) > 0 {
					buf = buf[:len(buf)-1]
					termbox.SetCell(x+utf8.RuneCountInString(string(buf)), y, ' ', fg, bg)
					termbox.SetCursor(x+len(buf), y)
					termbox.Flush()
				}
			case termbox.KeySpace:
				buf = append(buf, ' ')
				termbox.SetCell(x+len(buf)-1, y, ' ', fg, bg)
				termbox.SetCursor(x+len(buf), y)
				termbox.Flush()
			default:
				if ev.Ch != 0 {
					buf = append(buf, ev.Ch)
					termbox.SetCell(x+len(buf)-1, y, ev.Ch, fg, bg)
					termbox.SetCursor(x+len(buf), y)
					termbox.Flush()
				}
			}
		case termbox.EventResize:
			termbox.Flush()
		}
	}
}

type menuItem struct {
	label     string
	subLabel  string
	checkable bool // se true, la riga è una checkbox (es. "Download")
	checked   bool // stato della checkbox
}

// azione: "select" | "back" | "quit"
func showMenu(title string, items []menuItem, startIndex int, extraHint string) (int, string) {
	selected := startIndex
	if selected >= len(items) {
		selected = 0
	}
	offset := 0

	for {
		tbClear()
		_, h := termbox.Size()
		w := screenWidth()

		// Header
		row := tbDrawHeader(0)

		// Titolo pagina
		tbPrint(2, row, colRed, colDefault, title)
		row += 2

		listHeight := max(h-row-3, 1)

		if selected < offset {
			offset = selected
		}
		if selected >= offset+listHeight {
			offset = selected - listHeight + 1
		}

		// Disegna lista
		for i := 0; i < listHeight && offset+i < len(items); i++ {
			idx := offset + i
			item := items[idx]
			y := row + i

			isCurrent := idx == selected
			var rowFg, rowBg termbox.Attribute
			var prefix string
			if isCurrent {
				rowFg = colWhite
				rowBg = termbox.ColorRed
				prefix = "▶ "
			} else {
				rowFg = colWhite
				rowBg = colDefault
				prefix = "  "
			}

			// riempi la riga di sfondo
			tbFill(0, y, w, ' ', rowFg, rowBg)

			var label string
			if item.checkable {
				mark := " "
				if item.checked {
					mark = "x"
				}
				label = fmt.Sprintf("%s[%s] %s", prefix, mark, item.label)
			} else {
				label = fmt.Sprintf("%s %s", prefix, item.label)
			}
			tbPrint(1, y, rowFg, rowBg, label)
			if item.subLabel != "" {
				tbPrint(w-len([]rune(item.subLabel))-2, y, colMagenta, rowBg, item.subLabel)
			}
		}

		// Freccia scroll se ci sono altri elementi
		if offset+listHeight < len(items) {
			tbPrint(w/2, row+listHeight, colRed, colDefault, "▼ scorri")
		}
		if offset > 0 {
			tbPrint(w/2, row-1, colRed, colDefault, "▲ scorri")
		}

		hint := "↑↓ naviga  Enter seleziona  B torna  Q esci"
		if extraHint != "" {
			hint = extraHint
		}
		tbDrawFooter(hint)
		tbFlush()

		ev := termbox.PollEvent()
		if ev.Type == termbox.EventKey {
			switch ev.Key {
			case termbox.KeyArrowUp:
				if selected > 0 {
					selected--
				}
			case termbox.KeyArrowDown:
				if selected < len(items)-1 {
					selected++
				}
			case termbox.KeyEnter:
				return selected, "select"
			case termbox.KeyEsc:
				return selected, "back"
			case termbox.KeyDelete:
				return selected, "delete"
			}
			switch ev.Ch {
			case ' ':
				// Toggle della checkbox (indipendente dalla selezione qualità).
				if items[selected].checkable {
					items[selected].checked = !items[selected].checked
				}
				continue
			case 'b', 'B':
				return selected, "back"
			case 'q', 'Q':
				return selected, "quit"
			case 'd', 'D', 'r', 'R':
				return selected, "delete"
			}
		}
	}
}

// showSearchScreen mostra l'input di ricerca. Ritorna query, action ("search"|"settings"|"quit"|"favourites")
func showSearchScreen(providerName string, tui *PlayerTUI) (string, string) {
	for {
		tbClear()
		w := screenWidth()
		row := tbDrawHeader(0)
		tbPrint(2, row, colRed, colDefault, fmt.Sprintf("◈ Provider: %s", providerName))
		row += 2

		configs := tui.config

		shouldDisplayLastEpisodeWatched := configs.LastEpisodeWatched.Anime.Name != "Not watched"

		if shouldDisplayLastEpisodeWatched {
			tbPrint(2, row, colRed, colDefault, fmt.Sprintf("◈ Last episode watched: %s - ep %s", configs.LastEpisodeWatched.Anime.Name, configs.LastEpisodeWatched.EpisodeNumber))
			row += 2
		}

		inputStr := "  Cerca un anime"
		if shouldDisplayLastEpisodeWatched {
			inputStr += " (/resume to go back to the last anime watched) "
		}
		inputStr += ":"

		tbPrint(2, row, colMagenta, colDefault, inputStr)
		row++
		tbDrawSeparator(row)
		row++

		prompt := "▶ "
		tbPrint(2, row, colRed, colDefault, prompt)
		tbFill(2+len([]rune(prompt)), row, w-4-len([]rune(prompt)), '▁', colMagenta, colDefault)

		tbDrawFooter("Enter cerca  I impostazioni  P preferiti  A aggiorna  D download  Q esci")
		tbFlush()

		query := readLine(2+len([]rune(prompt)), row, colWhite, colDefault)
		if query == "" {
			// controlla se è stato premuto ESC (readLine ritorna "" anche con ESC)
			// In questo caso mostriamo di nuovo la schermata e catturiamo altri tasti
			// Gestiamo I/Q/P/A/D con un evento dopo
			tbClear()
			tbFlush()
			// leggiamo un singolo evento per gestire le scorciatoie
			ev := termbox.PollEvent()
			if ev.Type == termbox.EventKey {
				switch ev.Ch {
				case 'i', 'I':
					return "", "settings"
				case 'q', 'Q':
					return "", "quit"
				case 'p', 'P':
					return "", "favorites"
				case 'a', 'A':
					return "", "update"
				case 'd', 'D':
					return "", "downloads"
				}
				switch ev.Key {
				case termbox.KeyEsc:
					return "", "quit"
				}
			}
			continue
		}

		lower := strings.ToLower(query)
		if lower == "q" || lower == "quit" {
			return "", "quit"
		}
		if lower == "i" {
			return "", "settings"
		}
		if lower == "p" {
			return "", "favorites"
		}
		if lower == "a" {
			return "", "update"
		}
		if lower == "d" {
			return "", "downloads"
		}
		if lower == "/resume" {
			ctx := context.Background()
			quit := tui.runAllEpisodes(ctx, &configs.LastEpisodeWatched.Anime)
			if quit {
				return "", "quit"
			}
			continue
		}
		return query, "search"
	}
}

func showMessage(title, msg string, fg termbox.Attribute) {
	tbClear()
	w := screenWidth()
	row := tbDrawHeader(0)
	row++
	tbPrintCentered(row, fg, colDefault, title)
	row += 2
	// wrap lunga
	words := strings.Fields(msg)
	line := ""
	for _, w2 := range words {
		if len(line)+len(w2)+1 > w-4 {
			tbPrintCentered(row, colWhite, colDefault, line)
			row++
			line = w2
		} else {
			if line != "" {
				line += " "
			}
			line += w2
		}
	}
	if line != "" {
		tbPrintCentered(row, colWhite, colDefault, line)
	}
	tbFlush()
}

func showLoading(msg string) {
	showMessage("◈  Caricamento...", msg, colRed)
}

type PlayerTUI struct {
	client streaming.Provider
	config *Config
}

func NewPlayerTUI(client streaming.Provider, configs *Config) *PlayerTUI {
	return &PlayerTUI{client: client, config: configs}
}

func (p *PlayerTUI) Run() {
	if err := termbox.Init(); err != nil {
		fmt.Fprintln(os.Stderr, "Impossibile inizializzare termbox:", err)
		os.Exit(1)
	}
	defer termbox.Close()

	termbox.SetInputMode(termbox.InputEsc)

	for {
		query, action := showSearchScreen(p.client.Name(), p)
		switch action {
		case "quit":
			return
		case "favorites":
			if quit := p.runFavourites(); quit {
				return
			}
			continue
		case "update":
			if quit := p.runUpdate(); quit {
				return
			}
			continue
		case "settings":
			if quit := p.runSettings(); quit {
				return
			}
			continue
		case "downloads":
			if quit := p.runDownloadsLibrary(); quit {
				return
			}
			continue
		}

		// ricerca
		showLoading("Ricerca in corso per: " + query)
		ctx := context.Background()
		results, err := p.client.Search(ctx, query)
		if err != nil {
			p.showError("Errore ricerca", err.Error())
			continue
		}
		if len(results) == 0 {
			p.showError("Nessun risultato", "Nessun anime trovato per: "+query)
			continue
		}

		if quit := p.runSelectAnime(ctx, query, results); quit {
			return
		}
	}
}

func (p *PlayerTUI) runFavourites() bool {
	if len(p.config.SavedAnime) == 0 {
		p.showError("Preferiti", "Nessun anime salvato nei preferiti.")
		return false
	}

	lastSel := 0
	for {
		if len(p.config.SavedAnime) == 0 {
			p.showError("Preferiti", "Nessun altro preferito salvato.")
			return false
		}

		if lastSel >= len(p.config.SavedAnime) {
			lastSel = len(p.config.SavedAnime) - 1
		}

		items := make([]menuItem, len(p.config.SavedAnime))
		for i, anime := range p.config.SavedAnime {
			items[i] = menuItem{label: anime.Name}
		}

		idx, action := showMenu(
			"◈ Anime Preferiti",
			items, lastSel,
			"↑↓ naviga  Enter riproduci  D rimuovi  B torna  Q esci",
		)
		switch action {
		case "quit":
			return true
		case "back":
			return false
		case "delete":
			removed := p.config.SavedAnime[idx]
			p.config.SavedAnime = slices.Delete(p.config.SavedAnime, idx, idx+1)
			if err := SaveConfig(p.config); err != nil {
				p.showError("Errore salvataggio", err.Error())
			} else {
				// Mostra conferma se non ci sono più elementi, altrimenti aggiorna la lista
				if len(p.config.SavedAnime) == 0 {
					p.showError("Preferiti", fmt.Sprintf("\"%s\" rimosso dai preferiti.", removed.Name))
					return false
				}
			}
			lastSel = idx
		case "select":
			lastSel = idx
			selected := &p.config.SavedAnime[idx]
			ctx := context.Background()
			if quit := p.askLanguageAndRun(ctx, selected); quit {
				return true
			}
		}
	}
}

// runUpdate — controlla e applica aggiornamenti da GitHub
func (p *PlayerTUI) runUpdate() bool {
	currentVer := p.config.AppVersion
	if currentVer == "" {
		currentVer = AppVersion
	}

	updater := NewUpdater(DefaultRepo, currentVer, "anime")
	showLoading("Controllo aggiornamenti da GitHub...")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	release, hasUpdate, err := updater.CheckUpdate(ctx)
	if err != nil {
		p.showError("Errore aggiornamento", fmt.Sprintf("Impossibile verificare gli aggiornamenti: %v", err))
		return false
	}

	if !hasUpdate {
		p.showError("Nessun aggiornamento", fmt.Sprintf("Stai già utilizzando l'ultima versione disponibile (%s).", currentVer))
		return false
	}

	title := fmt.Sprintf("Aggiornamento trovato: %s (attuale: %s)", release.TagName, currentVer)
	items := []menuItem{
		{label: "Sì, aggiorna adesso", subLabel: "scarica e installa la nuova versione"},
		{label: "Annulla", subLabel: "torna alla ricerca"},
	}

	idx, action := showMenu(title, items, 0, "↑↓ naviga  Enter seleziona  B torna")
	if action != "select" || idx != 0 {
		return false
	}

	showLoading(fmt.Sprintf("Download e installazione di %s...", release.TagName))
	updateCtx, updateCancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer updateCancel()

	if err := updater.UpdateTo(updateCtx, release); err != nil {
		p.showError("Errore installazione", err.Error())
		return false
	}

	p.config.AppVersion = release.TagName
	if err := SaveConfig(p.config); err != nil {
		p.showError("Attenzione", "Aggiornato ma salvataggio config fallito: "+err.Error())
	}

	showMessage("Aggiornamento completato!", fmt.Sprintf("L'applicazione è stata aggiornata a %s con successo!\nRiavvia il programma per usare la nuova versione.\n\nPremi un tasto per uscire...", release.TagName), colGreen)
	termbox.PollEvent()
	return true
}

// runSelectAnime — pagina lista risultati di ricerca
func (p *PlayerTUI) runSelectAnime(ctx context.Context, query string, results []streaming.SearchResult) bool {
	items := make([]menuItem, len(results))
	for i, r := range results {
		items[i] = menuItem{label: r.Name}
	}
	lastSel := 0
	for {
		idx, action := showMenu(
			fmt.Sprintf("Risultati per \"%s\"", query),
			items, lastSel,
			"↑↓ naviga  Enter seleziona  B nuova ricerca  Q esci",
		)
		switch action {
		case "quit":
			return true
		case "back":
			return false
		case "select":
			lastSel = idx
			selected := results[idx]

			showLoading("Caricamento dettagli: " + selected.Name)
			anime, err := p.client.GetAnime(ctx, selected.URL)
			if err != nil {
				p.showError("Errore", err.Error())
				continue
			}

			if quit := p.askLanguageAndRun(ctx, anime); quit {
				return true
			}
		}
	}
}

func getLangDisplay(lang string) string {
	lower := strings.ToLower(strings.TrimSpace(lang))
	if lower == "jap" || lower == "jpn" || lower == "sub" {
		return "JAP"
	}
	return "ITA"
}

func getAnimeVariants(anime *streaming.Anime) (hasITA bool, epCountITA int, hasJPN bool, epCountJPN int) {
	if anime == nil || anime.Info == nil {
		return false, 0, false, 0
	}
	vList, ok := anime.Info["variants"].([]any)
	if !ok {
		return false, 0, false, 0
	}
	for _, item := range vList {
		if m, ok := item.(map[string]any); ok {
			lang, _ := m["language"].(string)
			cnt := 0
			if c, ok := m["episodes_count"].(float64); ok {
				cnt = int(c)
			} else if c, ok := m["episodes_count"].(int); ok {
				cnt = c
			}
			if strings.EqualFold(lang, "ita") {
				hasITA = true
				epCountITA = cnt
			} else if strings.EqualFold(lang, "jpn") || strings.EqualFold(lang, "jap") {
				hasJPN = true
				epCountJPN = cnt
			}
		}
	}
	return hasITA, epCountITA, hasJPN, epCountJPN
}

// animeHasMultipleLanguages ritorna true se l'anime ha sia ITA che JPN disponibili.
// Viene usato per decidere se mostrare il menù di selezione lingua.
func animeHasMultipleLanguages(anime *streaming.Anime) bool {
	hasITA, _, hasJPN, _ := getAnimeVariants(anime)
	return hasITA && hasJPN
}

// chooseLanguage mostra un menù per selezionare la lingua audio (ITA o JAP).
// Se l'anime ha entrambe le lingue disponibili mostra la selezione; se ne ha
// solo una la imposta automaticamente e ritorna "select" senza aprire nessun menù.
func (p *PlayerTUI) chooseLanguage(anime *streaming.Anime) string {
	hasITA, epCountITA, hasJPN, epCountJPN := getAnimeVariants(anime)

	// Se c'è solo una lingua (o nessuna informazione sulle varianti), la impostiamo
	// automaticamente senza mostrare il menù.
	if !animeHasMultipleLanguages(anime) {
		if hasJPN && !hasITA {
			anime.Language = "jap"
		} else {
			// default ITA (o provider senza varianti come AnimeWorld)
			if anime.Language == "" {
				anime.Language = "ita"
			}
		}
		if anime.Info != nil {
			anime.Info["language"] = anime.Language
		}
		return "select"
	}

	// Entrambe le lingue disponibili: mostra il menù di scelta.
	subITA := "Doppiaggio in italiano"
	if epCountITA > 0 {
		subITA = fmt.Sprintf("Doppiaggio in italiano (%d ep)", epCountITA)
	}

	subJPN := "Audio originale giapponese con sottotitoli"
	if epCountJPN > 0 {
		subJPN = fmt.Sprintf("Audio originale con sottotitoli (%d ep)", epCountJPN)
	}

	items := []menuItem{
		{label: "Italiano (ITA)", subLabel: subITA},
		{label: "Giapponese (JAP)", subLabel: subJPN},
	}

	initialSel := 0
	if getLangDisplay(anime.Language) == "JAP" {
		initialSel = 1
	}

	idx, action := showMenu(
		fmt.Sprintf("Lingua Audio — %s", anime.Name),
		items, initialSel,
		"↑↓ naviga  Enter seleziona  B torna  Q esci",
	)

	if action != "select" {
		return action
	}

	switch idx {
	case 0:
		anime.Language = "ita"
	case 1:
		anime.Language = "jap"
	}
	if anime.Info != nil {
		anime.Info["language"] = anime.Language
	}

	return "select"
}

// askLanguageAndRun chiede la lingua (ITA/JAP) all'apertura dell'anime e avvia il menù dell'anime
func (p *PlayerTUI) askLanguageAndRun(ctx context.Context, anime *streaming.Anime) bool {
	action := p.chooseLanguage(anime)
	switch action {
	case "quit":
		return true
	case "back":
		return false
	}
	return p.runAnimeMenu(ctx, anime)
}

// runAnimeMenu — menù episodi per un anime
func (p *PlayerTUI) runAnimeMenu(ctx context.Context, anime *streaming.Anime) bool {
	lastSel := 0
	for {
		isFav := slices.ContainsFunc(p.config.SavedAnime, func(animeCmp streaming.Anime) bool {
			return animeCmp.Name == anime.Name
		})

		favLabel := "Aggiungi tra i preferiti questo anime"
		if isFav {
			favLabel = "Rimuovi dai preferiti questo anime"
		}

		langLabel := getLangDisplay(anime.Language)
		multiLang := animeHasMultipleLanguages(anime)

		var items []menuItem
		items = append(items, menuItem{label: "Inserisci numero episodio direttamente (veloce)"})
		items = append(items, menuItem{label: "Visualizza tutti gli episodi disponibili e scegline uno"})
		if multiLang {
			items = append(items, menuItem{label: fmt.Sprintf("Cambia lingua audio (Attuale: %s)", langLabel)})
		}
		items = append(items, menuItem{label: favLabel})

		// indici logici
		idxEpInput := 0
		idxEpList := 1
		idxLang := -1 // non presente se !multiLang
		idxFav := 2
		if multiLang {
			idxLang = 2
			idxFav = 3
		}

		menuTitle := fmt.Sprintf("=== %s ===", anime.Name)
		if multiLang {
			menuTitle = fmt.Sprintf("=== %s [Audio: %s] ===", anime.Name, langLabel)
		}

		idx, action := showMenu(
			menuTitle,
			items, lastSel,
			"↑↓ naviga  Enter seleziona  B torna alla lista  Q esci",
		)
		switch action {
		case "quit":
			return true
		case "back":
			return false
		}
		lastSel = idx
		switch {
		case idx == idxEpInput:
			if quit := p.runEpisodeInput(ctx, anime); quit {
				return true
			}
		case idx == idxEpList:
			if quit := p.runAllEpisodes(ctx, anime); quit {
				return true
			}
		case multiLang && idx == idxLang:
			action := p.chooseLanguage(anime)
			if action == "quit" {
				return true
			}
		case idx == idxFav:
			if isFav {
				p.config.SavedAnime = slices.DeleteFunc(p.config.SavedAnime, func(a streaming.Anime) bool {
					return a.Name == anime.Name
				})
			} else {
				p.config.SavedAnime = append(p.config.SavedAnime, *anime)
			}
			err := SaveConfig(p.config)
			if err != nil {
				p.showError("Errore", "Errore nel salvataggio dei preferiti: "+err.Error())
				return true
			}
		}
	}
}

// runEpisodeInput — chiede numero episodio tramite input testuale
func (p *PlayerTUI) runEpisodeInput(ctx context.Context, anime *streaming.Anime) bool {
	for {
		tbClear()
		row := tbDrawHeader(0)
		tbPrint(2, row, colMagenta, colDefault, fmt.Sprintf("Episodio di: %s [Audio: %s]", anime.Name, getLangDisplay(anime.Language)))
		row += 2
		tbPrint(2, row, colWhite, colDefault, "Numero episodio (es. 1, 2, 12...):")
		row++
		tbDrawSeparator(row)
		row++
		prompt := "▶ "
		tbPrint(2, row, colRed, colDefault, prompt)
		tbDrawFooter("Enter conferma  Esc torna  Q esci")
		tbFlush()

		epNum := readLine(2+len([]rune(prompt)), row, colWhite, colDefault)
		if epNum == "" {
			return false
		}
		lower := strings.ToLower(epNum)
		if lower == "q" {
			return true
		}
		if lower == "b" {
			return false
		}

		showLoading(fmt.Sprintf("Risoluzione link episodio %s [%s]...", epNum, getLangDisplay(anime.Language)))
		episodes, err := p.client.GetEpisodes(ctx, anime, epNum)
		if err != nil {
			p.showError("Errore", err.Error())
			continue
		}

		var target *streaming.Episode
		for i := range episodes {
			if episodes[i].Number == epNum {
				target = &episodes[i]
				break
			}
		}
		if target == nil || target.StreamURL == "" {
			msg := "Stream non trovato."
			if target != nil && target.Err != nil {
				msg = target.Err.Error()
			}
			p.showError("Errore", msg)
			continue
		}

		if quit := p.runQualityMenu(target.StreamURL, target.Number, anime); quit {
			return true
		}
		return false
	}
}

// runAllEpisodes — scarica tutti gli episodi e mostra lista
func (p *PlayerTUI) runAllEpisodes(ctx context.Context, anime *streaming.Anime) bool {
	showLoading(fmt.Sprintf("Recupero lista completa episodi [%s]...", getLangDisplay(anime.Language)))
	episodes, err := p.client.GetEpisodes(ctx, anime)
	if err != nil {
		p.showError("Errore", err.Error())
		return false
	}
	if len(episodes) == 0 {
		p.showError("Nessun episodio", "Nessun episodio trovato.")
		return false
	}

	items := make([]menuItem, len(episodes))
	for i, ep := range episodes {
		status := getLangDisplay(anime.Language)
		if len(ep.Links) == 0 {
			status = "non disp."
		}
		items[i] = menuItem{
			label:    fmt.Sprintf("Episodio %s", ep.Number),
			subLabel: status,
		}
	}

	lastSel := 0
	for {
		idx, action := showMenu(
			fmt.Sprintf("Episodi [%s] — %s", getLangDisplay(anime.Language), anime.Name),
			items, lastSel,
			"↑↓ naviga  Enter riproduci  B torna  Q esci",
		)
		switch action {
		case "quit":
			return true
		case "back":
			return false
		}
		lastSel = idx
		ep := episodes[idx]
		if ep.StreamURL == "" {
			if len(ep.Links) == 0 {
				p.showError("Non disponibile", "Nessun video disponibile per l'episodio "+ep.Number)
				continue
			}

			showLoading(fmt.Sprintf("Risoluzione link episodio %s [%s]...", ep.Number, getLangDisplay(anime.Language)))
			resolved, err := p.client.GetEpisodes(ctx, anime, ep.Number)
			if err != nil {
				p.showError("Errore", err.Error())
				continue
			}

			var selected *streaming.Episode
			for i := range resolved {
				if resolved[i].Number == ep.Number {
					selected = &resolved[i]
					break
				}
			}
			if selected == nil || selected.StreamURL == "" {
				msg := "Stream non disponibile."
				if selected != nil && selected.Err != nil {
					msg = selected.Err.Error()
				}
				p.showError("Non disponibile", msg)
				continue
			}

			ep = *selected
			episodes[idx] = ep
		}
		if quit := p.runQualityMenu(ep.StreamURL, ep.Number, anime); quit {
			return true
		}
	}
}

// runQualityMenu — selezione qualità upscale.
// In fondo aggiunge la riga "Download" (checkbox, indipendente dalla qualità).
func (p *PlayerTUI) runQualityMenu(streamURL, epNum string, anime *streaming.Anime) bool {
	items := make([]menuItem, len(QualityPresets))
	for i, preset := range QualityPresets {
		items[i] = menuItem{
			label:    fmt.Sprintf("%-30s", preset.Name),
			subLabel: preset.Description,
		}
	}
	downloadIdx := len(items)
	items = append(items, menuItem{
		label:     "Download",
		subLabel:  "Scarica invece di riprodurre (applica lo shader e salva)",
		checkable: true,
		checked:   false,
	})

	lastSel := 0
	for {
		idx, action := showMenu(
			fmt.Sprintf("Qualità — Episodio %s", epNum),
			items, lastSel,
			"↑↓ naviga  Enter avvia  Space attiva/disattiva download  B torna  Q esci",
		)
		switch action {
		case "quit":
			return true
		case "back":
			return false
		}
		lastSel = idx

		// Enter sulla riga Download: toggle della checkbox (nessuna riproduzione/download diretto).
		if idx == downloadIdx {
			items[idx].checked = !items[idx].checked
			continue
		}

		preset := &QualityPresets[idx]
		downloadChecked := items[downloadIdx].checked

		renderRes := RenderSource
		if downloadChecked && len(preset.ShaderFiles) > 0 {
			res, action := p.chooseRenderResolution(epNum)
			switch action {
			case "quit":
				return true
			case "back":
				continue
			}
			renderRes = res
		}

		termbox.Close()

		p.config.LastEpisodeWatched = LastEpisodeWatched{
			Anime:         *anime,
			EpisodeNumber: epNum,
		}

		err := SaveConfig(p.config)
		if err != nil {
			p.showError("Errore salvando le configurazioni per l'ultimo anime", err.Error())
			// termbox è stato chiuso: lo reinizializziamo per poter continuare
			if initErr := termbox.Init(); initErr != nil {
				fmt.Fprintln(os.Stderr, "Impossibile reinizializzare termbox:", initErr)
				os.Exit(1)
			}
			termbox.SetInputMode(termbox.InputEsc)
			continue
		}

		fmt.Printf("\033[2J\033[H")
		if downloadChecked {
			fmt.Printf("%s▶  Download — Episodio %s — Preset: %s — Risoluzione rendering: %s%s\n", Green, epNum, preset.Name, renderRes, Reset)
			p.runDownload(streamURL, epNum, anime, preset, renderRes)
		} else {
			fmt.Printf("%s▶  Avvio mpv — Episodio %s — Preset: %s%s\n", Green, epNum, preset.Name, Reset)
			play(streamURL, preset.ID)
		}
		fmt.Printf("%s■  Terminato. Premi Invio per continuare...%s", Yellow, Reset)
		fmt.Scanln()

		// Reinizializza termbox dopo mpv / download
		if err := termbox.Init(); err != nil {
			fmt.Fprintln(os.Stderr, "Impossibile reinizializzare termbox:", err)
			os.Exit(1)
		}
		termbox.SetInputMode(termbox.InputEsc)
		return false
	}
}

// chooseRenderResolution chiede la risoluzione target del rendering di un
// download: sorgente (rendering diretto) oppure box 2K/4K con proporzioni
// invariate, come a schermo intero su un display di quella classe.
func (p *PlayerTUI) chooseRenderResolution(epNum string) (RenderResolution, string) {
	items := []menuItem{
		{label: "Risoluzione sorgente", subLabel: "Rendering diretto, nessun upscale"},
		{label: "2K (2560×1440)", subLabel: "Come a schermo intero su display 2K"},
		{label: "4K (3840×2160)", subLabel: "Come a schermo intero su display 4K — file più grande, encode più lento"},
	}
	idx, action := showMenu(
		fmt.Sprintf("Risoluzione rendering — Episodio %s", epNum),
		items, 0,
		"↑↓ naviga  Enter seleziona  B torna  Q esci",
	)
	if action != "select" {
		return RenderSource, action
	}
	return RenderResolution(idx), action
}

// runDownload avvia download + rendering (applicazione shader) e salvataggio.
// La UI di termine (progress bar) è già chiusa: l'avanzamento viene stampato su stdout.
func (p *PlayerTUI) runDownload(streamURL, epNum string, anime *streaming.Anime, preset *QualityPreset, renderRes RenderResolution) {
	shaderDir, err := ensureShaders()
	if err != nil {
		fmt.Printf("Attenzione: impossibile caricare gli shader (%v). Verranno usati i default di mpv se disponibili.\n", err)
	}

	mgr := NewDownloadManager(GetDownloadDir(p.config))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var lastPhase DownloadPhase
	finalPath, err := mgr.Download(ctx, streamURL, anime.Name, epNum, preset, shaderDir, renderRes, func(pi ProgressInfo) {
		// Throttle: ristampa quando cambia fase o a passi di 5% (o sempre se indeterminato).
		show := pi.Phase != lastPhase || pi.Percent == nil
		if pi.Percent != nil && int(*pi.Percent)%5 == 0 {
			show = true
		}
		if show {
			renderTerminalProgress(pi)
			lastPhase = pi.Phase
		}
	})

	fmt.Println() // chiude l'ultima riga di progresso
	if err != nil {
		fmt.Printf("%s✗  Download fallito: %v%s\n", Red, err, Reset)
		return
	}
	fmt.Printf("%s✓  Salvato in: %s%s\n", Green, finalPath, Reset)
}

// terminalWidth restituisce la larghezza utile del terminale: ioctl su
// stdout, poi la variabile COLUMNS, poi il fallback conservativo di 80.
func terminalWidth() int {
	if w := ioctlTerminalWidth(); w > 0 {
		return w
	}
	if cols, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && cols > 0 {
		return cols
	}
	return 80
}

// truncateRunes tronca s a al più max rune (le barre di progresso usano rune
// a larghezza singola: █, ░, →).
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// renderTerminalProgress stampa una progress bar su stdout (aggiornata in-place con \r).
// La riga viene troncata alla larghezza del terminale (meno una colonna):
// se andasse a capo, il \r tornerebbe solo all'inizio dell'ultima riga
// visiva e i pezzi precedenti si accumulerebbero a ogni aggiornamento.
func renderTerminalProgress(pi ProgressInfo) {
	const barWidth = 26
	var bar, pctStr string
	if pi.Percent != nil {
		pct := int(*pi.Percent)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		filled := pct * barWidth / 100
		bar = strings.Repeat("█", filled) + strings.Repeat("░", barWidth-filled)
		pctStr = fmt.Sprintf("%3d%%", pct)
	} else {
		bar = strings.Repeat("░", barWidth)
		pctStr = "  -%"
	}
	phaseLabel := strings.ToUpper(pi.Phase.String())
	if pi.Phase == PhaseDone || pi.Phase == PhaseError || pi.Phase == PhaseCancelled {
		fmt.Printf("%s [%s] %s  %s\n", phaseLabel, bar, pctStr, pi.Message)
		return
	}
	line := fmt.Sprintf("%s [%s] %s  %s", phaseLabel, bar, pctStr, pi.Message)
	fmt.Printf("\r\033[K%s", truncateRunes(line, terminalWidth()-1))
}

// runSettings — impostazioni provider e directory download
func (p *PlayerTUI) runSettings() bool {
	items := []menuItem{
		{label: "Provider di streaming", subLabel: p.client.Name()},
		{label: "Directory download", subLabel: GetDownloadDir(p.config)},
	}
	lastSel := 0
	for {
		idx, action := showMenu(
			"=== Impostazioni ===",
			items, lastSel,
			"↑↓ naviga  Enter seleziona  B torna  Q esci",
		)
		switch action {
		case "quit":
			return true
		case "back":
			return false
		}
		lastSel = idx
		switch idx {
		case 0:
			// unica opzione: cambio provider
			if quit := p.runSelectProvider(); quit {
				return true
			}
			// aggiorna subLabel dopo cambio
			items[0].subLabel = p.client.Name()
		case 1:
			if quit := p.runChooseDownloadDir(); quit {
				return true
			}
			items[1].subLabel = GetDownloadDir(p.config)
		}
	}
}

// runChooseDownloadDir permette di scegliere la cartella destinazione dei download.
func (p *PlayerTUI) runChooseDownloadDir() bool {
	current := GetDownloadDir(p.config)
	items := []menuItem{
		{label: "Scegli con file picker", subLabel: "apri il selettore cartelle del sistema operativo"},
		{label: "Inserisci percorso manualmente", subLabel: current},
		{label: "Usa Desktop (predefinito)", subLabel: GetDesktopDir()},
	}
	idx, action := showMenu(
		"=== Scegli directory download ===",
		items, 0,
		"↑↓ naviga  Enter seleziona  B torna",
	)
	if action != "select" {
		return false
	}

	save := func(path string) bool {
		if err := ValidateDownloadDir(path); err != nil {
			p.showError("Directory non valida", err.Error())
			return false
		}
		cfg, err := LoadConfig()
		if err != nil {
			cfg = DefaultConfig()
		}
		cfg.DownloadDir = path
		if err := SaveConfig(cfg); err != nil {
			p.showError("Errore salvataggio", err.Error())
			return false
		}
		p.config = cfg
		return true
	}

	switch idx {
	case 0:
		path, ok := chooseDirectoryNative()
		if !ok || path == "" {
			p.showError("Annullato", "Nessuna cartella scelta.")
			return false
		}
		save(path)
	case 1:
		path := p.promptText("Percorso cartella download", current)
		if path == "" {
			return false
		}
		save(path)
	case 2:
		cfg, err := LoadConfig()
		if err != nil {
			cfg = DefaultConfig()
		}
		cfg.DownloadDir = ""
		if err := SaveConfig(cfg); err != nil {
			p.showError("Errore salvataggio", err.Error())
			return false
		}
		p.config = cfg
	}
	return false
}

// promptText chiede una stringa all'utente tramite readLine (termbox già attivo).
func (p *PlayerTUI) promptText(title, current string) string {
	tbClear()
	row := tbDrawHeader(0)
	tbPrint(2, row, colMagenta, colDefault, title)
	row += 2
	tbPrint(2, row, colWhite, colDefault, current)
	row++
	tbDrawSeparator(row)
	row++
	prompt := "▶ "
	tbPrint(2, row, colRed, colDefault, prompt)
	tbDrawFooter("Enter conferma  Esc annulla")
	tbFlush()
	val := readLine(2+len([]rune(prompt)), row, colWhite, colDefault)
	if val == "" {
		return current
	}
	return val
}

// chooseDirectoryNative apre il file picker del sistema operativo (se disponibile).
// Ritorna il percorso scelto e true se l'utente ha confermato.
func chooseDirectoryNative() (string, bool) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("osascript", "-e", `POSIX path of (choose folder with prompt "Scegli la cartella per i download dei video anime")`)
	case "linux":
		if _, err := exec.LookPath("zenity"); err == nil {
			cmd = exec.Command("zenity", "--file-selection", "--directory", "--title", "Scegli la cartella per i download")
		} else if _, err := exec.LookPath("kdialog"); err == nil {
			cmd = exec.Command("kdialog", "--getexistingdirectory", os.Getenv("HOME"))
		}
	case "windows":
		cmd = exec.Command("powershell", "-NoProfile", "-Command",
			`Add-Type -AssemblyName System.Windows.Forms; $f=New-Object System.Windows.Forms.FolderBrowserDialog; $f.ShowDialog() -eq 'OK'; $f.SelectedPath`)
	}
	if cmd == nil {
		return "", false
	}
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	path := strings.TrimSpace(string(out))
	if path == "" {
		return "", false
	}
	return path, true
}

// runSelectProvider — scelta provider
func (p *PlayerTUI) runSelectProvider() bool {
	providerItems := []menuItem{
		{label: "AnimeWorld", subLabel: "più stabile"},
		{label: "AnimeUnity", subLabel: "qualità più alta / FHD"},
	}
	idx, action := showMenu(
		"--- Seleziona Provider ---",
		providerItems, 0,
		"↑↓ naviga  Enter seleziona  B torna  Q esci",
	)
	switch action {
	case "quit":
		return true
	case "back":
		return false
	}

	var pref string
	var client streaming.Provider
	switch idx {
	case 0:
		pref = "animeworld"
		client = streaming.NewAnimeWorldClient()
	case 1:
		pref = "animeunity"
		client = streaming.NewAnimeUnityClient()
	}

	p.client = client

	cfg, err := LoadConfig()
	if err != nil {
		cfg = DefaultConfig()
	}
	cfg.Preference = pref
	if err := SaveConfig(cfg); err != nil {
		p.showError("Attenzione", "Impossibile salvare la preferenza: "+err.Error())
	}
	return false
}

// showError — mostra un messaggio d'errore e attende un tasto
func (p *PlayerTUI) showError(title, msg string) {
	tbClear()
	row := tbDrawHeader(0)
	row++
	tbPrintCentered(row, colRed, colDefault, "✗  "+title)
	row += 2

	w := screenWidth()
	words := strings.Fields(msg)
	line := ""
	for _, wd := range words {
		if len(line)+len(wd)+1 > w-4 {
			tbPrintCentered(row, colWhite, colDefault, line)
			row++
			line = wd
		} else {
			if line != "" {
				line += " "
			}
			line += wd
		}
	}
	if line != "" {
		tbPrintCentered(row, colWhite, colDefault, line)
	}

	tbDrawFooter("Premi un tasto per continuare...")
	tbFlush()
	termbox.PollEvent()
}

// runDownloadsLibrary mostra la libreria dei video scaricati, organizzata per anime.
// Legge il filesystem al volo (niente database, riflette file rimossi esternamente).
func (p *PlayerTUI) runDownloadsLibrary() bool {
	downloadDir := GetDownloadDir(p.config)
	if err := ValidateDownloadDir(downloadDir); err != nil {
		p.showError("Directory download", fmt.Sprintf("Non valida o inaccessibile: %v\nScegline un'altra in Impostazioni.", err))
		return false
	}

	lastSel := 0
	for {
		grouped, err := groupedDownloadFiles(downloadDir)
		if err != nil {
			p.showError("Errore lettura", err.Error())
			return false
		}
		if len(grouped) == 0 {
			p.showError("Download", fmt.Sprintf("Nessun anime scaricato in:\n%s", downloadDir))
			return false
		}

		animes := sortedKeys(grouped)
		items := make([]menuItem, len(animes))
		for i, a := range animes {
			items[i] = menuItem{label: a, subLabel: fmt.Sprintf("%d episodio/i", len(grouped[a]))}
		}

		idx, action := showMenu(
			fmt.Sprintf("◈ Video Scaricati — %s", downloadDir),
			items, lastSel,
			"↑↓ naviga  Enter episodi  B torna  Q esci",
		)
		switch action {
		case "quit":
			return true
		case "back":
			return false
		case "delete":
			// A livello anime non si elimina: si torna indietro.
			continue
		}
		lastSel = idx
		if quit := p.runDownloadEpisodes(downloadDir, animes[idx], grouped[animes[idx]]); quit {
			return true
		}
	}
}

// runDownloadEpisodes mostra gli episodi di un anime scaricato (lettura del filesystem).
func (p *PlayerTUI) runDownloadEpisodes(downloadDir, anime string, files []string) bool {
	if len(files) == 0 {
		reloaded, _ := groupedDownloadFiles(downloadDir)
		files = reloaded[anime]
		if len(files) == 0 {
			p.showError("Nessun episodio", fmt.Sprintf("Nessun file per %s.", anime))
			return false
		}
	}

	type epFile struct {
		name    string
		episode string
		quality string
	}
	meta := make([]epFile, len(files))
	items := make([]menuItem, len(files))
	for i, f := range files {
		ep, q := parseDownloadFileName(f)
		meta[i] = epFile{name: f, episode: ep, quality: q}
		label := f
		if ep != "" || q != "" {
			label = fmt.Sprintf("%s  ·  ep %s  ·  %s", f, ep, q)
		}
		items[i] = menuItem{label: label, subLabel: f}
	}

	lastSel := 0
	for {
		idx, action := showMenu(
			fmt.Sprintf("Episodi — %s", anime),
			items, lastSel,
			"↑↓ naviga  Enter dettagli  D elimina  B torna  Q esci",
		)
		switch action {
		case "quit":
			return true
		case "back":
			return false
		case "delete":
			target := filepath.Join(downloadDir, anime, meta[idx].name)
			if err := os.Remove(target); err != nil {
				p.showError("Errore eliminazione", err.Error())
			} else {
				// Ricarica dal filesystem (file rimosso riflesso immediatamente).
				if quit := p.runDownloadEpisodes(downloadDir, anime, nil); quit {
					return true
				}
				return false
			}
		}
		lastSel = idx

		m := meta[idx]
		p.showError("Dettagli episodio", fmt.Sprintf(
			"File: %s\nPercorso: %s\nAnime: %s\nEpisodio: %s\nQualità: %s",
			m.name, filepath.Join(downloadDir, anime, m.name), anime, m.episode, m.quality,
		))
	}
}

// sortedKeys ritorna le chiavi di una mappa ordinate alfabeticamente.
func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
