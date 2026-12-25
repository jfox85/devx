package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/jfox85/devx/ask"
	"github.com/jfox85/devx/caddy"
	"github.com/jfox85/devx/claude"
	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/update"
	"github.com/jfox85/devx/version"
	"github.com/spf13/viper"
)

type sessionItem struct {
	name              string
	projectAlias      string
	projectName       string
	branch            string
	path              string
	ports             map[string]int
	routes            map[string]string
	attentionFlag     bool
	attentionReason   string
	attentionTime     time.Time
	additions         int    // Git diff additions count
	deletions         int    // Git diff deletions count
	displayName       string // raw DisplayName from metadata (empty if not set)
	gatepostEnabled   bool
	gatepostLogsURL   string
	gatepostBypass    bool
	gatepostProviders []string
	gatepostMode      string
	pinned            bool
	activityAt        time.Time
}

type sessionViewMode string

const (
	sessionViewRecent   sessionViewMode = "recent"
	sessionViewProjects sessionViewMode = "projects"
)

func normalizedSessionView(value string) sessionViewMode {
	if value == string(sessionViewProjects) {
		return sessionViewProjects
	}
	return sessionViewRecent
}

func sortSessionItems(items []sessionItem, view sessionViewMode) {
	compareRecent := func(a, b sessionItem) bool {
		if !a.activityAt.Equal(b.activityAt) {
			if a.activityAt.IsZero() {
				return false
			}
			if b.activityAt.IsZero() {
				return true
			}
			return a.activityAt.After(b.activityAt)
		}
		return a.name < b.name
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].pinned != items[j].pinned {
			return items[i].pinned
		}
		if items[i].pinned || view == sessionViewRecent {
			return compareRecent(items[i], items[j])
		}
		if items[i].projectAlias != items[j].projectAlias {
			if items[i].projectAlias == "" {
				return false
			}
			if items[j].projectAlias == "" {
				return true
			}
			return items[i].projectAlias < items[j].projectAlias
		}
		if items[i].attentionFlag != items[j].attentionFlag {
			return items[i].attentionFlag
		}
		return items[i].name < items[j].name
	})
}

type projectItem struct {
	alias       string
	name        string
	path        string
	description string
}

// displayEntry maps a session index to its position in the filtered view.
type displayEntry struct {
	sessIdx   int // index into model.sessions
	filterIdx int // position in filtered view (-1 if not filtered)
}

type state int

const (
	stateList state = iota
	stateCreating
	stateProjectSelect
	stateConfirm
	stateHostnames
	stateProjectManagement
	stateProjectAdd
	stateRenaming
	stateAskApproval
)

type model struct {
	sessions        []sessionItem
	cursor          int
	scrollOffset    int // index of first visible session in list
	state           state
	help            help.Model
	keys            keyMap
	textInput       textinput.Model
	confirmMsg      string
	confirmFunc     func()
	deleteTarget    string
	pendingAsk      *ask.Request
	width           int
	height          int
	err             error
	statusMsg       string
	showPreview     bool
	hostnames       []string
	hostnameCursor  int
	projects        []projectItem
	projectCursor   int
	selectedProject string
	// createAgent is the agent chosen in the create view ("" = default);
	// Tab cycles it.
	createAgent string
	createYolo  bool
	// createDefaultAgent caches the project/global default for the create
	// view so rendering does not re-read config files on every frame.
	createDefaultAgent        string
	createDefaultAgentProject string
	caddyWarning              string
	// Update availability
	updateAvailable bool
	updateVersion   string
	currentVersion  string
	// Performance monitoring
	debugMode     bool
	debugLevel    int // 1=basic, 2=verbose
	updateCount   int
	lastMemStats  runtime.MemStats
	memStatsCount int
	debugLogger   *log.Logger
	// Timer frequency tracking
	lastPreviewRefresh time.Time
	lastSessionRefresh time.Time
	// Cached regex for better performance
	ansiRegex *regexp.Regexp
	// Cache tmux content to avoid excessive subprocess calls
	tmuxContentCache  map[string]string
	tmuxUpdateTimes   map[string]time.Time
	tmuxSessionStates map[string]bool // Track if session exists to reduce logging
	// Git stats caching
	gitStatsCache           map[string]gitStatsEntry
	gitStatsTTLSelected     time.Duration
	gitStatsTTLOthers       time.Duration
	baseBranchTTL           time.Duration
	maxStatsUpdatesPerCycle int
	// MRU slots
	numberedSlots     map[int]string // slot number -> session name
	slotsBootstrapped bool           // true after first bootstrap pass
	// Search/filter fields
	filterActive    bool
	searchInput     textinput.Model
	searchFilter    string
	filteredIndices []int // indices into m.sessions that match the filter
	searchCursor    int   // cursor within filtered results
	sessionView     sessionViewMode
	persistence     tuiPersistence
}

func truncateFooter(text string, width int) string {
	if width <= 0 || lipgloss.Width(text) <= width {
		return text
	}
	result := make([]rune, 0, width)
	for _, r := range text {
		candidate := string(append(result, r))
		if lipgloss.Width(candidate)+1 > width {
			return string(result) + "…"
		}
		result = append(result, r)
	}
	return string(result)
}

// viewOverheadLines returns the estimated number of non-session lines rendered
// in the non-preview list view (logo, header, banners). Used by listView and
// the non-preview path of ensureCursorVisible to keep scroll math consistent.
func (m *model) viewOverheadLines() int {
	overhead := 4 // 1 "Sessions" header line + 1 blank line + 2 scroll-indicator/buffer lines
	if m.updateAvailable {
		overhead += 2
	}
	if m.caddyWarning != "" {
		overhead += 2
	}
	if m.height >= 35 {
		overhead += 10 // logo: 9 lines (MarginTop 1 + 7 content + MarginBottom 1) + "\n" separator
	}
	return overhead
}

// previewSessionBudget returns the line budget passed to renderSessionList in
// preview mode. Must stay in sync with the calculation in listView().
func (m *model) footerHeight() int {
	if m.help.ShowAll {
		return lipgloss.Height(m.help.View(m.keys))
	}
	return 1
}

func (m *model) renderFooter(text string) string {
	contentWidth := m.width - footerStyle.GetHorizontalFrameSize()
	if contentWidth < 1 {
		contentWidth = 1
	}
	return footerStyle.Render(truncateFooter(text, contentWidth))
}

func (m *model) searchBoxHeight() int {
	if !m.filterActive {
		return 0
	}
	var box strings.Builder
	m.renderSearchBox(&box, m.width)
	return lipgloss.Height(box.String())
}

func minimumSessionBudget() int {
	return lipgloss.Height(headerStyle.Render("* Pinned")+"\n") + 3
}

func (m *model) nonPreviewSessionBudget() int {
	lines := (m.height - m.footerHeight() - 1) - m.viewOverheadLines() - m.searchBoxHeight()
	if lines < minimumSessionBudget() {
		return minimumSessionBudget()
	}
	return lines
}

func (m *model) previewSessionBudget() int {
	logoLineCount := 0
	if m.height >= 35 {
		logoLineCount = 10 // logo: 9 lines (MarginTop 1 + 7 content + MarginBottom 1) + "\n" separator
	}
	paneHeight := m.height - 6 - logoLineCount
	const paneChrome = 4 // sessionListStyle: border top+bottom (2) + padding top+bottom (2)
	overhead := 4        // base: "Sessions\n\n" (2) + scroll indicator reserve (2)
	if m.updateAvailable {
		overhead += 2
	}
	if m.caddyWarning != "" {
		overhead += 2
	}
	lines := paneHeight - paneChrome - overhead - max(0, m.footerHeight()-1) - m.searchBoxHeight()
	if lines < minimumSessionBudget() {
		return minimumSessionBudget()
	}
	return lines
}

func (m *model) sessionSection(sess sessionItem) (key, header string) {
	if sess.pinned {
		return "pinned", "* Pinned"
	}
	if m.sessionView == sessionViewProjects {
		header = "No Project"
		if sess.projectAlias != "" {
			if sess.projectName != "" {
				header = fmt.Sprintf("%s (%s)", sess.projectName, sess.projectAlias)
			} else {
				header = sess.projectAlias
			}
		}
		return "project:" + sess.projectAlias, header
	}
	return "recent", "Recent"
}

// lastVisibleSession simulates the session rendering loop to find the index of
// the last session that would actually be rendered for the given scrollOffset.
// This accounts for project-group headers and blank separators consuming extra
// lines — something a simple index-arithmetic estimate cannot do.
func (m *model) lastVisibleSession(scrollOffset int) int {
	if len(m.sessions) == 0 {
		return -1
	}
	sessionLines := m.previewSessionBudget()
	if !m.showPreview {
		sessionLines = m.nonPreviewSessionBudget()
	}

	linesRendered := 0
	if scrollOffset > 0 {
		linesRendered++ // "↑ more sessions..." indicator
	}

	currentSection := ""
	last := scrollOffset - 1

	for i, sess := range m.sessions {
		if i < scrollOffset {
			continue
		}
		if linesRendered >= sessionLines-1 {
			break
		}

		section, header := m.sessionSection(sess)
		if section != currentSection {
			if currentSection != "" && linesRendered > 0 {
				linesRendered++
				if linesRendered >= sessionLines-1 {
					break
				}
			}
			currentSection = section
			linesRendered += lipgloss.Height(headerStyle.Render(header) + "\n")
			if linesRendered >= sessionLines-1 {
				break
			}
		}

		last = i
		linesRendered++
		if !m.showPreview && i == m.cursor {
			details := strings.TrimSuffix(m.getSessionDetails(sess), "\n")
			if details != "" {
				linesRendered += lipgloss.Height(details)
			}
		}
	}

	return last
}

func (m *model) ensureCursorVisible() {
	if m.cursor < m.scrollOffset {
		m.scrollOffset = m.cursor
		return
	}
	for m.scrollOffset < len(m.sessions)-1 && m.cursor > m.lastVisibleSession(m.scrollOffset) {
		m.scrollOffset++
	}
}

// gitStatsEntry holds cached additions/deletions for a repo+branch
type gitStatsEntry struct {
	additions int
	deletions int
	updatedAt time.Time
}

type keyMap struct {
	Up          key.Binding
	Down        key.Binding
	Enter       key.Binding
	Create      key.Binding
	Delete      key.Binding
	Open        key.Binding
	Edit        key.Binding
	Hostnames   key.Binding
	Projects    key.Binding
	Preview     key.Binding
	ClaudeHooks key.Binding
	Update      key.Binding
	Quit        key.Binding
	Help        key.Binding
	Back        key.Binding
	Search      key.Binding
	Rename      key.Binding
	Pin         key.Binding
	SortView    key.Binding
}

var keys = keyMap{
	Up: key.NewBinding(
		key.WithKeys("up", "k"),
		key.WithHelp("↑/k", "up"),
	),
	Down: key.NewBinding(
		key.WithKeys("down", "j"),
		key.WithHelp("↓/j", "down"),
	),
	Enter: key.NewBinding(
		key.WithKeys("enter"),
		key.WithHelp("enter", "attach session"),
	),
	Create: key.NewBinding(
		key.WithKeys("c", "n"),
		key.WithHelp("c/n", "create new"),
	),
	Delete: key.NewBinding(
		key.WithKeys("d", "x"),
		key.WithHelp("d/x", "delete"),
	),
	Open: key.NewBinding(
		key.WithKeys("o"),
		key.WithHelp("o", "open routes"),
	),
	Edit: key.NewBinding(
		key.WithKeys("e"),
		key.WithHelp("e", "edit in editor"),
	),
	Hostnames: key.NewBinding(
		key.WithKeys("h"),
		key.WithHelp("h", "view hostnames"),
	),
	Projects: key.NewBinding(
		key.WithKeys("P"),
		key.WithHelp("P", "manage projects"),
	),
	Preview: key.NewBinding(
		key.WithKeys("p"),
		key.WithHelp("p", "toggle preview"),
	),
	ClaudeHooks: key.NewBinding(
		key.WithKeys("C"),
		key.WithHelp("C", "init Claude hooks"),
	),
	Update: key.NewBinding(
		key.WithKeys("u"),
		key.WithHelp("u", "update devx"),
	),
	Quit: key.NewBinding(
		key.WithKeys("q", "ctrl+c"),
		key.WithHelp("q", "quit"),
	),
	Help: key.NewBinding(
		key.WithKeys("?"),
		key.WithHelp("?", "toggle help"),
	),
	Back: key.NewBinding(
		key.WithKeys("esc"),
		key.WithHelp("esc", "back"),
	),
	Search: key.NewBinding(
		key.WithKeys("/"),
		key.WithHelp("/", "search"),
	),
	Rename: key.NewBinding(
		key.WithKeys("r"),
		key.WithHelp("r", "rename"),
	),
	Pin: key.NewBinding(
		key.WithKeys("*"),
		key.WithHelp("*", "pin session"),
	),
	SortView: key.NewBinding(
		key.WithKeys("v"),
		key.WithHelp("v", "switch session view"),
	),
}

func (k keyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.Help, k.Quit}
}

func (k keyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Up, k.Down, k.Enter},
		{k.Create, k.Delete, k.Open},
		{k.Pin, k.SortView, k.Search, k.Preview},
		{k.Help, k.Quit},
	}
}

type tuiPersistence interface {
	LoadSessionView() (string, error)
	SaveSessionView(string) error
	SetPinned(string, bool) error
}

type diskTUIPersistence struct{}

func (diskTUIPersistence) LoadSessionView() (string, error)  { return config.LoadTUISessionView() }
func (diskTUIPersistence) SaveSessionView(view string) error { return config.SetTUISessionView(view) }
func (diskTUIPersistence) SetPinned(name string, pinned bool) error {
	store, err := session.LoadSessions()
	if err != nil {
		return err
	}
	return store.SetPinned(name, pinned)
}

func InitialModel() *model {
	return initialModel(diskTUIPersistence{})
}

func initialModel(persistence tuiPersistence) *model {
	ti := textinput.New()
	ti.Placeholder = "session-name"
	ti.CharLimit = session.MaxSessionNameLen

	si := textinput.New()
	si.Placeholder = "search sessions..."
	si.CharLimit = 50

	// Check for debug mode and level via environment variable
	debugEnv := os.Getenv("DEVX_DEBUG")
	debugMode := debugEnv != ""
	debugLevel := 1 // Default to basic
	if debugEnv == "2" {
		debugLevel = 2 // Verbose mode
	}

	// Set up debug logger if enabled
	var debugLogger *log.Logger
	if debugMode {
		// Create debug log file in temp directory
		logFile, err := os.OpenFile("/tmp/devx-debug.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			// Fall back to discard if file creation fails
			debugLogger = log.New(io.Discard, "", 0)
		} else {
			debugLogger = log.New(logFile, "[DEVX_DEBUG] ", log.LstdFlags|log.Lmicroseconds)
			debugLogger.Printf("=== Debug session started ===")
		}
	} else {
		debugLogger = log.New(io.Discard, "", 0)
	}

	// Pre-compile regex for performance
	ansiRegex := regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	initialView, _ := persistence.LoadSessionView()

	m := model{
		sessions:                []sessionItem{},
		state:                   stateList,
		help:                    help.New(),
		keys:                    keys,
		textInput:               ti,
		searchInput:             si,
		showPreview:             true, // Enable preview by default
		width:                   80,   // Default width
		height:                  24,   // Default height
		updateAvailable:         false,
		updateVersion:           "",
		currentVersion:          "",
		debugMode:               debugMode,
		debugLogger:             debugLogger,
		ansiRegex:               ansiRegex,
		tmuxContentCache:        make(map[string]string),
		tmuxUpdateTimes:         make(map[string]time.Time),
		tmuxSessionStates:       make(map[string]bool),
		lastPreviewRefresh:      time.Now(),
		lastSessionRefresh:      time.Now(),
		debugLevel:              debugLevel,
		gitStatsCache:           make(map[string]gitStatsEntry),
		gitStatsTTLSelected:     5 * time.Second,
		gitStatsTTLOthers:       2 * time.Minute,
		baseBranchTTL:           time.Hour,
		maxStatsUpdatesPerCycle: 5,
		numberedSlots:           make(map[int]string),
		sessionView:             normalizedSessionView(initialView),
		persistence:             persistence,
	}

	if debugMode {
		m.debugLogger.Printf("TUI initialized in debug mode")
		runtime.ReadMemStats(&m.lastMemStats)
	}

	return &m
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.loadSessions, m.loadPendingAsk, m.refreshPreview(), m.refreshSessions(), m.checkCaddyHealth(), m.checkForUpdates)
}

type pendingAskMsg struct{ req *ask.Request }

type askHandledMsg struct{ status string }

func (m *model) loadPendingAsk() tea.Msg {
	reqs, err := ask.NewStore().Pending()
	if err != nil || len(reqs) == 0 {
		return nil
	}
	return pendingAskMsg{req: reqs[0]}
}

func (m *model) loadSessions() tea.Msg {
	store, err := session.LoadSessions()
	if err != nil {
		return errMsg{err}
	}

	// Load project registry to get project names
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		return errMsg{err}
	}

	sessions := make([]sessionItem, 0, len(store.Sessions))

	// Note: selected session staleness is handled after sessions are loaded in Update
	for name, sess := range store.Sessions {
		projectName := sess.ProjectAlias // Default to alias
		if sess.ProjectAlias != "" {
			if project, err := registry.GetProject(sess.ProjectAlias); err == nil {
				projectName = project.Name
			}
		}

		// Defer filling git stats until Update (avoid concurrent map access)
		additions, deletions := 0, 0

		activityAt, _ := sess.ActivityAt()
		sessions = append(sessions, sessionItem{
			name:              name,
			projectAlias:      sess.ProjectAlias,
			projectName:       projectName,
			branch:            sess.Branch,
			path:              sess.Path,
			ports:             sess.Ports,
			routes:            sess.Routes,
			attentionFlag:     sess.AttentionFlag,
			attentionReason:   sess.AttentionReason,
			attentionTime:     sess.AttentionTime,
			additions:         additions,
			deletions:         deletions,
			displayName:       sess.DisplayName,
			gatepostEnabled:   sess.Target.Gatepost.Enabled,
			gatepostLogsURL:   fmt.Sprintf("http://127.0.0.1:%d/api/gatepost/logs?session=%s", viper.GetInt("web_port"), url.QueryEscape(sess.Name)),
			gatepostBypass:    sess.Target.Gatepost.Bypass,
			gatepostProviders: sess.Target.Gatepost.RegisteredProviders,
			gatepostMode:      sess.Target.Gatepost.ProviderMode,
			pinned:            sess.Pinned,
			activityAt:        activityAt,
		})
	}

	sortSessionItems(sessions, m.sessionView)

	return sessionsLoadedMsg{sessions: sessions, store: store}
}

func (m *model) loadProjects() tea.Msg {
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		return errMsg{err}
	}

	projects := make([]projectItem, 0, len(registry.Projects))
	for alias, proj := range registry.Projects {
		projects = append(projects, projectItem{
			alias:       alias,
			name:        proj.Name,
			path:        proj.Path,
			description: proj.Description,
		})
	}

	// Sort projects by alias
	sort.Slice(projects, func(i, j int) bool {
		return projects[i].alias < projects[j].alias
	})

	return projectsLoadedMsg{projects}
}

type sessionsLoadedMsg struct {
	sessions []sessionItem
	store    *session.SessionStore // carry store to avoid reloading for slots
}

type projectsLoadedMsg struct {
	projects []projectItem
}

type sessionCreationStartedMsg struct{}

type projectSelectionNeededMsg struct{}

type projectAddedMsg struct {
	name       string
	alias      string
	path       string
	configNote string
}

type hostnamesLoadedMsg struct {
	hostnames []string
}

type errMsg struct{ err error }

type updateAvailableMsg struct {
	available      bool
	currentVersion string
	latestVersion  string
}

type sessionCreatedMsg struct {
	sessionName string
}
type sessionDeletedMsg struct{}
type attachToNewSessionMsg struct {
	sessionName string
}
type refreshPreviewMsg struct{}
type refreshSessionsMsg struct{}
type gitStatsMsg struct {
	key         string
	additions   int
	deletions   int
	sessionName string
}
type caddyHealthMsg struct {
	warning string
}
type claudeHooksMsg struct {
	success bool
	message string
}

func (e errMsg) Error() string { return e.err.Error() }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.updateCount++

	// Log memory stats every 50 updates in debug mode
	if m.debugMode && m.updateCount%50 == 0 {
		m.logMemoryStats()
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.help.Width = msg.Width
		m.ensureCursorVisible()

	case tea.KeyMsg:
		// Handle error state - allow user to clear error and return to list
		if m.err != nil {
			switch {
			case key.Matches(msg, m.keys.Quit):
				return m, tea.Quit
			default:
				// Any other key clears the error and returns to list
				m.err = nil
				m.state = stateList
			}
			return m, nil
		}

		switch m.state {
		case stateAskApproval:
			if key.Matches(msg, m.keys.Quit) {
				return m, tea.Quit
			}
			switch strings.ToLower(msg.String()) {
			case "y":
				req := m.pendingAsk
				m.pendingAsk = nil
				m.state = stateList
				return m, approvePendingAsk(req, false)
			case "a":
				req := m.pendingAsk
				m.pendingAsk = nil
				m.state = stateList
				return m, approvePendingAsk(req, true)
			case "n":
				req := m.pendingAsk
				m.pendingAsk = nil
				m.state = stateList
				return m, denyPendingAsk(req)
			case "esc":
				m.pendingAsk = nil
				m.state = stateList
				return m, nil
			}

		case stateList:
			// When filter is active, intercept keys for the search input
			if m.filterActive {
				switch {
				case key.Matches(msg, m.keys.Back): // Esc
					m.filterActive = false
					m.searchInput.Blur()
					m.searchFilter = ""
					m.filteredIndices = nil
					m.searchCursor = 0

				case msg.Type == tea.KeyEnter:
					// Jump cursor to selected filtered result, close filter
					if len(m.filteredIndices) > 0 && m.searchCursor < len(m.filteredIndices) {
						m.cursor = m.filteredIndices[m.searchCursor]
					}
					m.filterActive = false
					m.searchInput.Blur()
					m.searchFilter = ""
					m.filteredIndices = nil
					m.searchCursor = 0
					m.ensureCursorVisible()

				case msg.Type == tea.KeyUp:
					if m.searchCursor > 0 {
						m.searchCursor--
					}

				case msg.Type == tea.KeyDown:
					if len(m.filteredIndices) > 0 && m.searchCursor < len(m.filteredIndices)-1 {
						m.searchCursor++
					}

				default:
					var cmd tea.Cmd
					m.searchInput, cmd = m.searchInput.Update(msg)
					m.searchFilter = strings.ToLower(strings.TrimSpace(m.searchInput.Value()))
					m.filteredIndices = nil
					m.searchCursor = 0
					for i, sess := range m.sessions {
						if m.searchFilter == "" || strings.Contains(strings.ToLower(sess.name), m.searchFilter) {
							m.filteredIndices = append(m.filteredIndices, i)
						}
					}
					return m, cmd
				}
				return m, nil
			}

			switch {
			case key.Matches(msg, m.keys.Quit):
				return m, tea.Quit

			case key.Matches(msg, m.keys.Search):
				m.filterActive = true
				m.searchInput.Reset()
				m.searchInput.Focus()
				m.searchFilter = ""
				m.filteredIndices = nil
				m.searchCursor = 0
				return m, textinput.Blink

			case key.Matches(msg, m.keys.Up):
				if m.cursor > 0 {
					m.cursor--
					m.ensureCursorVisible()
				}

			case key.Matches(msg, m.keys.Down):
				if m.cursor < len(m.sessions)-1 {
					m.cursor++
					m.ensureCursorVisible()
				}

			case key.Matches(msg, m.keys.Enter):
				if len(m.sessions) > 0 {
					selected := m.sessions[m.cursor]
					return m, m.attachSession(selected.name)
				}

			case key.Matches(msg, m.keys.Create):
				return m, m.startSessionCreation()

			case key.Matches(msg, m.keys.Delete):
				if len(m.sessions) > 0 {
					selected := m.sessions[m.cursor]
					m.confirmMsg = fmt.Sprintf("Delete session '%s'? (y/n)", selected.name)
					m.deleteTarget = selected.name
					m.state = stateConfirm
				}

			case key.Matches(msg, m.keys.Open):
				if len(m.sessions) > 0 {
					selected := m.sessions[m.cursor]
					return m, m.openRoutes(selected.name)
				}

			case key.Matches(msg, m.keys.Edit):
				if len(m.sessions) > 0 {
					selected := m.sessions[m.cursor]
					return m, m.editInEditor(selected.name)
				}

			case key.Matches(msg, m.keys.Hostnames):
				// Pass the selected session if one is selected
				var selectedSession string
				if len(m.sessions) > 0 && m.cursor < len(m.sessions) {
					selectedSession = m.sessions[m.cursor].name
				}
				return m, m.loadHostnames(selectedSession)

			case key.Matches(msg, m.keys.Projects):
				m.state = stateProjectManagement
				return m, m.loadProjectsForManagement()

			case key.Matches(msg, m.keys.Preview):
				wasEnabled := m.showPreview
				m.showPreview = !m.showPreview
				if wasEnabled && !m.showPreview {
					// Clear tmux cache when disabling preview
					m.tmuxContentCache = make(map[string]string)
					m.tmuxUpdateTimes = make(map[string]time.Time)
					m.tmuxSessionStates = make(map[string]bool)
					if m.debugMode {
						m.debugLogger.Printf("Preview disabled, cleared tmux cache")
					}
				}

			case key.Matches(msg, m.keys.Help):
				m.help.ShowAll = !m.help.ShowAll
				m.ensureCursorVisible()

			case key.Matches(msg, m.keys.Rename):
				if len(m.sessions) > 0 {
					sess := m.sessions[m.cursor]
					m.state = stateRenaming
					prefill := sess.displayName
					if prefill == "" {
						prefill = sess.name
					}
					m.textInput.SetValue(prefill)
					m.textInput.Focus()
				}

			case key.Matches(msg, m.keys.Pin):
				if len(m.sessions) > 0 {
					name := m.sessions[m.cursor].name
					pinned := !m.sessions[m.cursor].pinned
					if err := m.persistence.SetPinned(name, pinned); err != nil {
						m.statusMsg = fmt.Sprintf("pin: save failed: %v", err)
					} else {
						m.sessions[m.cursor].pinned = pinned
						sortSessionItems(m.sessions, m.sessionView)
						m.cursor = m.sessionIndexByName(name)
						m.ensureCursorVisible()
						if pinned {
							m.statusMsg = "session pinned"
						} else {
							m.statusMsg = "session unpinned"
						}
					}
				}

			case key.Matches(msg, m.keys.SortView):
				selectedName := ""
				if len(m.sessions) > 0 {
					selectedName = m.sessions[m.cursor].name
				}
				if m.sessionView == sessionViewRecent {
					m.sessionView = sessionViewProjects
				} else {
					m.sessionView = sessionViewRecent
				}
				sortSessionItems(m.sessions, m.sessionView)
				if selectedName != "" {
					m.cursor = m.sessionIndexByName(selectedName)
				}
				if err := m.persistence.SaveSessionView(string(m.sessionView)); err != nil {
					m.statusMsg = fmt.Sprintf("view: %s (preference save failed: %v)", m.sessionView, err)
				} else {
					m.statusMsg = fmt.Sprintf("view: %s", m.sessionView)
				}
				m.ensureCursorVisible()

			// Handle number keys 1-9 for quick navigation (MRU slot-based)
			case msg.String() >= "1" && msg.String() <= "9":
				slot := int(msg.String()[0] - '0')
				if sessName, ok := m.numberedSlots[slot]; ok {
					if idx := m.sessionIndexByName(sessName); idx >= 0 {
						m.cursor = idx
						m.ensureCursorVisible()
					}
				}
			}

		case stateCreating:
			switch {
			case key.Matches(msg, m.keys.Back):
				m.state = stateList
				m.textInput.Blur()

			case msg.Type == tea.KeyEnter:
				name := strings.TrimSpace(m.textInput.Value())
				if name != "" {
					if !session.IsValidSessionName(name) {
						m.err = fmt.Errorf("invalid session name %q: must start with a letter or digit and contain only letters, digits, dots, underscores, hyphens, or slashes", name)
						m.state = stateList
						m.textInput.Blur()
						return m, nil
					}
					m.state = stateList
					m.textInput.Blur()
					return m, m.createSession(name)
				}

			case msg.Type == tea.KeyTab || msg.Type == tea.KeyShiftTab:
				m.createAgent = cycleAgent(m.effectiveCreateAgent(), msg.Type == tea.KeyTab)
				if !agentHasYolo(m.createAgent) {
					m.createYolo = false
				}

			case msg.Type == tea.KeyCtrlY:
				if agentHasYolo(m.effectiveCreateAgent()) {
					m.createYolo = !m.createYolo
				}

			default:
				var cmd tea.Cmd
				m.textInput, cmd = m.textInput.Update(msg)
				return m, cmd
			}

		case stateConfirm:
			switch strings.ToLower(msg.String()) {
			case "y":
				// Handle session deletion
				if m.deleteTarget != "" {
					target := m.deleteTarget
					m.state = stateList
					m.confirmMsg = ""
					m.deleteTarget = ""
					return m, m.deleteSession(target)
				}
				// Handle other confirmations (project deletion)
				if m.confirmFunc != nil {
					m.confirmFunc()
					m.confirmFunc = nil
					m.confirmMsg = ""
					// If we're in project management, reload projects
					if m.state == stateProjectManagement {
						return m, m.loadProjectsForManagement()
					}
					return m, nil
				}
			case "n":
				// Return to previous state based on context
				if m.deleteTarget != "" {
					m.state = stateList
					m.deleteTarget = ""
				} else if m.state == stateProjectManagement {
					// Stay in project management
				} else {
					m.state = stateList
				}
				m.confirmMsg = ""
				m.confirmFunc = nil
			}

		case stateHostnames:
			switch {
			case key.Matches(msg, m.keys.Back), key.Matches(msg, m.keys.Quit):
				m.state = stateList
				m.hostnames = nil
				m.hostnameCursor = 0

			case key.Matches(msg, m.keys.Up):
				if m.hostnameCursor > 0 {
					m.hostnameCursor--
				}

			case key.Matches(msg, m.keys.Down):
				if m.hostnameCursor < len(m.hostnames)-1 {
					m.hostnameCursor++
				}

			case key.Matches(msg, m.keys.Enter):
				if len(m.hostnames) > 0 {
					hostname := m.hostnames[m.hostnameCursor]
					m.state = stateList
					return m, m.openHostname(hostname)
				}
			}

		case stateProjectSelect:
			switch {
			case key.Matches(msg, m.keys.Back), key.Matches(msg, m.keys.Quit):
				m.state = stateList
				m.projects = nil
				m.projectCursor = 0

			case key.Matches(msg, m.keys.Up):
				if m.projectCursor > 0 {
					m.projectCursor--
				}

			case key.Matches(msg, m.keys.Down):
				if m.projectCursor < len(m.projects)-1 {
					m.projectCursor++
				}

			case key.Matches(msg, m.keys.Enter):
				if len(m.projects) > 0 {
					m.selectedProject = m.projects[m.projectCursor].alias
					m.state = stateCreating
					m.textInput.Reset()
					m.textInput.Focus()
					return m, textinput.Blink
				}

			// Handle number keys 1-9 for quick project selection
			case msg.String() >= "1" && msg.String() <= "9":
				// Convert to 0-based index
				targetIndex := int(msg.String()[0] - '1')
				if targetIndex < len(m.projects) {
					m.selectedProject = m.projects[targetIndex].alias
					m.state = stateCreating
					m.textInput.Reset()
					m.textInput.Focus()
					return m, textinput.Blink
				}
			}

		case stateProjectManagement:
			switch {
			case key.Matches(msg, m.keys.Back), key.Matches(msg, m.keys.Quit):
				m.state = stateList
				m.projects = nil
				m.projectCursor = 0
				m.statusMsg = "" // Clear status message

			case key.Matches(msg, m.keys.Up):
				if m.projectCursor > 0 {
					m.projectCursor--
				}

			case key.Matches(msg, m.keys.Down):
				if m.projectCursor < len(m.projects)-1 {
					m.projectCursor++
				}

			case key.Matches(msg, m.keys.Create):
				m.state = stateProjectAdd
				m.textInput.Reset()
				m.textInput.Focus()
				return m, textinput.Blink

			case key.Matches(msg, m.keys.Delete):
				if len(m.projects) > 0 {
					project := m.projects[m.projectCursor]
					m.confirmMsg = fmt.Sprintf("Remove project '%s'?", project.name)
					m.confirmFunc = func() {
						// Remove project
						registry, _ := config.LoadProjectRegistry()
						_ = registry.RemoveProject(project.alias)
						// Return to project management
						m.state = stateProjectManagement
					}
					m.state = stateConfirm
					return m, nil
				}

			case key.Matches(msg, m.keys.ClaudeHooks):
				// Initialize Claude hooks for current working directory
				return m, m.initClaudeHooks()

			case key.Matches(msg, m.keys.Update):
				// Only allow update if one is available and we can self-update
				if m.updateAvailable && update.CanSelfUpdate() {
					m.confirmMsg = fmt.Sprintf("Update devx from %s to %s?", m.currentVersion, m.updateVersion)
					m.confirmFunc = func() {
						// Perform update
						if err := update.PerformUpdate(false); err != nil {
							m.statusMsg = fmt.Sprintf("Update failed: %v", err)
						} else {
							m.statusMsg = "Update successful! Please restart devx."
						}
					}
					m.state = stateConfirm
					return m, nil
				} else if !update.CanSelfUpdate() {
					m.statusMsg = "Cannot self-update. " + update.GetUpdateInstructions()
					return m, nil
				}
			}

		case stateProjectAdd:
			switch {
			case key.Matches(msg, m.keys.Back):
				m.state = stateProjectManagement
				return m, m.loadProjectsForManagement()

			case key.Matches(msg, m.keys.Enter):
				path := m.textInput.Value()
				if path != "" {
					return m, m.addProject(path)
				}

			default:
				var cmd tea.Cmd
				m.textInput, cmd = m.textInput.Update(msg)
				return m, cmd
			}

		case stateRenaming:
			switch {
			case key.Matches(msg, m.keys.Back):
				m.state = stateList
				m.textInput.Blur()

			case key.Matches(msg, m.keys.Enter):
				newName := m.textInput.Value()
				if !session.IsValidDisplayName(newName) {
					m.statusMsg = fmt.Sprintf("invalid name (max %d chars, no control characters)", session.MaxDisplayNameLen)
					return m, nil
				}
				sess := m.sessions[m.cursor]
				displayName := newName
				if displayName == sess.name {
					displayName = ""
				}
				store, err := session.LoadSessions()
				if err != nil {
					m.statusMsg = fmt.Sprintf("rename: load failed: %v", err)
				} else if err := store.UpdateSession(sess.name, func(s *session.Session) {
					s.DisplayName = displayName
				}); err != nil {
					m.statusMsg = fmt.Sprintf("rename: save failed: %v", err)
				} else {
					m.sessions[m.cursor].displayName = displayName
				}
				m.state = stateList
				m.textInput.Blur()

			default:
				m.textInput, _ = m.textInput.Update(msg)
			}
		}

	case sessionsLoadedMsg:
		preservedName := ""
		if m.cursor >= 0 && m.cursor < len(m.sessions) {
			preservedName = m.sessions[m.cursor].name
		}
		preservedFilterName := ""
		if m.filterActive && m.searchCursor >= 0 && m.searchCursor < len(m.filteredIndices) {
			index := m.filteredIndices[m.searchCursor]
			if index >= 0 && index < len(m.sessions) {
				preservedFilterName = m.sessions[index].name
			}
		}
		m.sessions = msg.sessions
		if preservedName != "" {
			if selectedIndex := m.sessionIndexByName(preservedName); selectedIndex >= 0 {
				m.cursor = selectedIndex
			}
		}
		if m.cursor >= len(m.sessions) {
			m.cursor = len(m.sessions) - 1
		}
		if m.cursor < 0 {
			m.cursor = 0
		}
		// Clamp scrollOffset to valid range; do NOT reset to 0 on every refresh
		// because sessions reload every ~2s and resetting would make the list
		// jump to the top constantly.
		if m.scrollOffset >= len(m.sessions) && len(m.sessions) > 0 {
			m.scrollOffset = len(m.sessions) - 1
		}
		if m.scrollOffset < 0 {
			m.scrollOffset = 0
		}
		m.ensureCursorVisible()

		// Apply cached git stats to the in-memory sessions (safe in Update loop)
		for i := range m.sessions {
			key := m.statsKey(m.sessions[i].path, m.sessions[i].branch)
			if entry, ok := m.gitStatsCache[key]; ok {
				m.sessions[i].additions = entry.additions
				m.sessions[i].deletions = entry.deletions
			}
		}

		// Rebuild filteredIndices if filter is active so they stay in sync
		if m.filterActive && m.searchFilter != "" {
			m.filteredIndices = nil
			for i, sess := range m.sessions {
				if strings.Contains(strings.ToLower(sess.name), m.searchFilter) {
					m.filteredIndices = append(m.filteredIndices, i)
				}
			}
			if preservedFilterName != "" {
				for filterIndex, sessionIndex := range m.filteredIndices {
					if m.sessions[sessionIndex].name == preservedFilterName {
						m.searchCursor = filterIndex
						break
					}
				}
			}
			if m.searchCursor >= len(m.filteredIndices) {
				m.searchCursor = len(m.filteredIndices) - 1
			}
			if m.searchCursor < 0 {
				m.searchCursor = 0
			}
		}

		// Load numbered slots from the store we already have
		slotStore := msg.store
		if slotStore != nil {
			slotStore.ReconcileSlots()
			// Bootstrap: fill any free slots (1-9) with unslotted sessions,
			// but only on the first load to avoid repeated work every 2s.
			if !m.slotsBootstrapped {
				// Apply slot reconciliation + bootstrap against the LATEST
				// on-disk store under the sessions lock, so this 2s tick never
				// clobbers another process's concurrent session writes (e.g. a
				// gatepost create persisting Target).
				err := slotStore.Mutate(func(fresh *session.SessionStore) error {
					fresh.ReconcileSlots()
					names := make([]string, 0, len(fresh.Sessions))
					for name := range fresh.Sessions {
						names = append(names, name)
					}
					sort.Strings(names)
					for i := 1; i <= 9; i++ {
						if _, taken := fresh.NumberedSlots[i]; taken {
							continue
						}
						// Find an unslotted session to fill this free slot
						for _, name := range names {
							if fresh.GetSlotForSession(name) == 0 {
								fresh.NumberedSlots[i] = name
								break
							}
						}
					}
					return nil
				})
				// Only mark bootstrap complete on success so a transient lock/IO
				// failure retries on the next refresh tick instead of skipping
				// slot bootstrap permanently.
				if err == nil {
					m.slotsBootstrapped = true
				}
			}
			m.numberedSlots = slotStore.NumberedSlots
		} else {
			m.numberedSlots = make(map[int]string)
		}

		// Schedule background git stats updates with TTLs (selected prioritized)
		var cmds []tea.Cmd
		now := time.Now()
		var selectedName string
		if len(m.sessions) > 0 && m.cursor >= 0 && m.cursor < len(m.sessions) {
			selectedName = m.sessions[m.cursor].name
		}

		// Helper to check staleness
		isStale := func(path, branch, name string) bool {
			key := m.statsKey(path, branch)
			entry, ok := m.gitStatsCache[key]
			if !ok {
				return true
			}
			ttl := m.gitStatsTTLOthers
			if name == selectedName {
				ttl = m.gitStatsTTLSelected
			}
			return now.Sub(entry.updatedAt) > ttl
		}

		// Always try to refresh selected if stale
		updates := 0
		if selectedName != "" {
			sel := m.sessions[m.cursor]
			if isStale(sel.path, sel.branch, sel.name) {
				cmds = append(cmds, m.queueGitStats(sel.path, sel.branch, sel.name))
				updates++
			}
		}

		// Refresh a limited number of other stale sessions
		for i := range m.sessions {
			if updates >= m.maxStatsUpdatesPerCycle {
				break
			}
			// Skip selected (already handled)
			if selectedName != "" && m.sessions[i].name == selectedName {
				continue
			}
			s := m.sessions[i]
			if isStale(s.path, s.branch, s.name) {
				cmds = append(cmds, m.queueGitStats(s.path, s.branch, s.name))
				updates++
			}
		}

		if len(cmds) > 0 {
			return m, tea.Batch(cmds...)
		}

	case hostnamesLoadedMsg:
		m.hostnames = msg.hostnames
		m.hostnameCursor = 0
		m.state = stateHostnames

	case projectsLoadedMsg:
		m.projects = msg.projects
		m.projectCursor = 0
		// Don't change state here - let the caller decide the state

	case sessionCreationStartedMsg:
		m.state = stateCreating
		m.textInput.Reset()
		m.textInput.Focus()
		return m, textinput.Blink

	case projectSelectionNeededMsg:
		m.state = stateProjectSelect
		return m, m.loadProjects

	case projectAddedMsg:
		// Show success message briefly, then return to project management
		m.err = nil // Clear any previous errors
		m.state = stateProjectManagement

		// Create a success message
		m.statusMsg = fmt.Sprintf("✓ Added project '%s' (%s) at %s%s",
			msg.name, msg.alias, msg.path, msg.configNote)

		// Reload the project list
		return m, m.loadProjectsForManagement()

	case sessionCreatedMsg:
		// Reload sessions first, then attach to the newly created session
		return m, tea.Batch(
			m.loadSessions,
			func() tea.Msg {
				// Small delay to ensure sessions are loaded
				time.Sleep(100 * time.Millisecond)
				return attachToNewSessionMsg(msg)
			},
		)

	case sessionDeletedMsg:
		return m, m.loadSessions

	case attachToNewSessionMsg:
		// Attach to the newly created session
		return m, m.attachSession(msg.sessionName)

	case refreshPreviewMsg:
		// Only refresh if we're in preview mode
		if m.showPreview && m.state == stateList {
			m.lastPreviewRefresh = time.Now()
			return m, m.refreshPreview()
		}

	case refreshSessionsMsg:
		// Reload sessions to reflect changes and continue periodic refresh
		m.lastSessionRefresh = time.Now()
		return m, tea.Batch(m.loadSessions, m.loadPendingAsk, m.refreshSessions())

	case gitStatsMsg:
		// Update cache
		m.gitStatsCache[msg.key] = gitStatsEntry{additions: msg.additions, deletions: msg.deletions, updatedAt: time.Now()}
		// Update the in-memory sessions list for immediate UI feedback
		for i := range m.sessions {
			if m.sessions[i].name == msg.sessionName {
				m.sessions[i].additions = msg.additions
				m.sessions[i].deletions = msg.deletions
				break
			}
		}
		return m, nil

	case caddyHealthMsg:
		m.caddyWarning = msg.warning
		m.ensureCursorVisible()

	case updateAvailableMsg:
		m.updateAvailable = msg.available
		m.currentVersion = msg.currentVersion
		m.updateVersion = msg.latestVersion
		m.ensureCursorVisible()

	case claudeHooksMsg:
		if msg.success {
			m.statusMsg = msg.message
			m.debugLogger.Printf("Claude hooks initialized successfully")
		} else {
			m.err = errors.New(msg.message)
			m.debugLogger.Printf("Claude hooks initialization failed: %s", msg.message)
		}
		// No need to reload project data - just update the UI
		return m, nil

	case pendingAskMsg:
		if msg.req != nil && m.state == stateList {
			m.pendingAsk = msg.req
			m.state = stateAskApproval
		}
		return m, nil

	case askHandledMsg:
		m.statusMsg = fmt.Sprintf("ask %s", msg.status)
		return m, m.loadPendingAsk

	case errMsg:
		m.err = msg.err
		m.state = stateList
		// Log the error for debugging
		m.debugLogger.Printf("TUI Error: %v", msg.err)
	}

	return m, nil
}

func (m *model) View() string {
	if m.err != nil {
		// Make the error display more prominent and detailed
		errorBox := lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("196")). // Red
			Foreground(lipgloss.Color("196")).       // Red text
			Padding(1, 2).
			Margin(1, 0).
			Width(m.width - 4)

		errorContent := fmt.Sprintf("ERROR\n\n%s\n\nPress any key to continue or 'q' to quit.", m.err)
		return errorBox.Render(errorContent)
	}

	var content string

	switch m.state {
	case stateList:
		content = m.listView()
	case stateCreating:
		content = m.createView()
	case stateProjectSelect:
		content = m.projectSelectView()
	case stateConfirm:
		content = m.confirmView()
	case stateHostnames:
		content = m.hostnamesView()
	case stateProjectManagement:
		content = m.projectManagementView()
	case stateProjectAdd:
		content = m.projectAddView()
	case stateRenaming:
		content = m.renameView()
	case stateAskApproval:
		content = m.askApprovalView()
	}

	// Create footer with commands
	var footer string
	if m.help.ShowAll {
		footer = m.help.View(m.keys)
	} else {
		switch m.state {
		case stateList:
			if m.filterActive {
				footer = m.renderFooter("↑/↓: navigate • enter: jump to session • esc: cancel search")
			} else {
				text := fmt.Sprintf("view: %s • ↑/↓ navigate • enter attach • * pin • v switch view • / search • c create • d delete • ? help • q quit", m.sessionView)
				footer = m.renderFooter(text)
			}
		case stateCreating:
			footer = m.renderFooter("enter: create session • tab: change agent • ctrl+y: permission prompts • esc: cancel")
		case stateProjectSelect:
			footer = m.renderFooter("↑/↓: navigate • 1-9: jump • enter: select project • esc: back • q: quit")
		case stateConfirm:
			footer = m.renderFooter("y: confirm • n: cancel")
		case stateHostnames:
			footer = m.renderFooter("↑/↓: navigate • enter: open in browser • esc: back • q: quit")
		case stateProjectManagement:
			footer = m.renderFooter("↑/↓: navigate • c: add project • d: remove project • C: init Claude hooks • esc: back • q: quit")
		case stateProjectAdd:
			footer = m.renderFooter("enter: add project • esc: cancel")
		case stateRenaming:
			footer = m.renderFooter("enter: save rename • esc: cancel")
		case stateAskApproval:
			footer = m.renderFooter("y: approve once • a: approve always • n: deny • esc: dismiss • q: quit")
		}
	}

	// Calculate available height for content
	// Account for footer height and some padding
	footerHeight := lipgloss.Height(footer)
	availableHeight := m.height - footerHeight - 1

	// Make sure we have a reasonable minimum height
	if availableHeight < 10 {
		availableHeight = 10
	}

	// Apply height constraint to prevent overflow
	return lipgloss.NewStyle().
		Height(availableHeight).
		MaxHeight(availableHeight).
		Render(content) + "\n" + footer
}

func (m *model) buildFilteredEntries() []displayEntry {
	if m.filterActive && m.searchFilter != "" && m.filteredIndices != nil {
		entries := make([]displayEntry, len(m.filteredIndices))
		for fi, si := range m.filteredIndices {
			entries[fi] = displayEntry{sessIdx: si, filterIdx: fi}
		}
		return entries
	}
	entries := make([]displayEntry, len(m.sessions))
	for i := range m.sessions {
		entries[i] = displayEntry{sessIdx: i, filterIdx: -1}
	}
	return entries
}

// renderSessionList renders the session list into w.
// lineBudget, when > 0, enables scroll-windowing: in normal mode sessions before
// m.scrollOffset are skipped; in filter mode the window tracks m.searchCursor so
// all matching sessions are reachable. Rendering stops when the budget is exhausted
// and ↑/↓ indicators are shown at the edges. Pass 0 for unlimited.
func (m *model) renderSessionList(w *strings.Builder, entries []displayEntry, showDetails bool, lineBudget ...int) {
	if m.filterActive && m.searchFilter != "" && len(entries) == 0 {
		w.WriteString(dimStyle.Render("  No matching sessions") + "\n")
		return
	}

	budget := 0
	if len(lineBudget) > 0 {
		budget = lineBudget[0]
	}

	// Apply scroll windowing when a budget is set.
	// Normal mode: skip sessions whose full-list index is before m.scrollOffset.
	// Filter mode: derive an offset from m.searchCursor so the selected filtered
	// result is always visible, regardless of its position in the full list.
	scrollOffset := 0
	filterScrollOffset := 0
	if budget > 0 {
		if m.filterActive && m.searchFilter != "" {
			// Keep the selected filtered result visible near the bottom of the window.
			// usableLines reserves 1 line for "↑ more" (top) and 1 for "↓ more" (bottom).
			usableLines := budget - 2
			if m.searchCursor >= usableLines {
				filterScrollOffset = m.searchCursor - usableLines + 1
			}
		} else {
			scrollOffset = m.scrollOffset
		}
	}

	linesRendered := 0
	if scrollOffset > 0 || filterScrollOffset > 0 {
		w.WriteString(dimStyle.Render("  ↑ more sessions...") + "\n")
		linesRendered++
	}

	var currentSection string
	showSections := !(m.filterActive && m.searchFilter != "")
	for _, entry := range entries {
		// Skip entries that are above the current scroll window.
		if entry.filterIdx >= 0 {
			if entry.filterIdx < filterScrollOffset {
				continue
			}
		} else if entry.sessIdx < scrollOffset {
			continue
		}

		// Reserve the last line for the "↓ more" indicator.
		if budget > 0 && linesRendered >= budget-1 {
			w.WriteString(dimStyle.Render("  ↓ more sessions...") + "\n")
			return
		}

		sess := m.sessions[entry.sessIdx]

		section, header := m.sessionSection(sess)
		if section != currentSection {
			if showSections {
				if currentSection != "" {
					w.WriteString("\n")
					linesRendered++
					if budget > 0 && linesRendered >= budget-1 {
						w.WriteString(dimStyle.Render("  ↓ more sessions...") + "\n")
						return
					}
				}
				renderedHeader := headerStyle.Render(header) + "\n"
				w.WriteString(renderedHeader)
				linesRendered += lipgloss.Height(renderedHeader)
				if budget > 0 && linesRendered >= budget-1 {
					w.WriteString(dimStyle.Render("  ↓ more sessions...") + "\n")
					return
				}
			}
			currentSection = section
		}

		// Cursor logic: use searchCursor when filtering, else main cursor
		isSelected := false
		if entry.filterIdx >= 0 {
			isSelected = entry.filterIdx == m.searchCursor
		} else {
			isSelected = m.cursor == entry.sessIdx
		}

		cursor := "  "
		if isSelected {
			cursor = "> "
		}

		// Add MRU slot number if this session has one
		numberPrefix := "   "
		for slot, name := range m.numberedSlots {
			if name == sess.name {
				numberPrefix = fmt.Sprintf("%d. ", slot)
				break
			}
		}

		// Add pin/attention indicators. The pin marker is ASCII-safe so terminal
		// width calculations remain stable.
		indicator := " "
		if sess.pinned {
			indicator = "*"
		} else if sess.attentionFlag {
			indicator = "🔔"
		}

		// Show display name if set, with real name dimmed
		label := sess.name
		if sess.displayName != "" {
			label = sess.displayName + " " + dimStyle.Render("("+sess.name+")")
		}

		line := fmt.Sprintf("%s%s%s %s", cursor, numberPrefix, indicator, label)
		if isSelected {
			line = selectedStyle.Render(line)
		}
		w.WriteString(line + "\n")
		linesRendered++

		// Show details for selected session (inline, only when not filtering)
		if showDetails && !m.filterActive && m.cursor == entry.sessIdx {
			details := m.getSessionDetails(sess)
			lines := strings.Split(strings.TrimSuffix(details, "\n"), "\n")
			for _, line := range lines {
				if budget > 0 && linesRendered >= budget-1 {
					break
				}
				w.WriteString(dimStyle.Render(line) + "\n")
				linesRendered++
			}
		}
	}
}

func (m *model) renderSearchBox(w *strings.Builder, availableWidth int) {
	if m.filterActive {
		w.WriteString("\n")
		// Fit search box to available width
		// Account for MarginLeft(2) + border(2) + padding(2) = 6 chars of overhead
		boxWidth := availableWidth - 6
		if boxWidth > 40 {
			boxWidth = 40
		}
		if boxWidth < 15 {
			boxWidth = 15
		}
		searchBox := lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("170")).
			Padding(0, 1).
			Width(boxWidth).
			MarginLeft(2)
		w.WriteString(searchBox.Render("/ " + m.searchInput.View()))
	}
}

func (m *model) listView() string {
	var logo string
	if m.height >= 35 {
		logo = logoStyle.Width(m.width).Render(`
  ____            __  __
 |  _ \  _____   _\ \/ /
 | | | |/ _ \ \ / /\  / 
 | |_| |  __/\ V / /  \ 
 |____/ \___| \_/ /_/\_\
                        `)
	}

	if len(m.sessions) == 0 {
		prefix := ""
		if logo != "" {
			prefix = logo + "\n"
		}
		return prefix + headerStyle.Render("Sessions") + "\n\n" +
			"  No sessions found.\n\n" +
			"  Press 'c' to create a new session.\n"
	}

	if !m.showPreview {
		// Original full-width layout
		var b strings.Builder
		if logo != "" {
			b.WriteString(logo + "\n")
		}
		b.WriteString(headerStyle.Render("Sessions") + "\n\n")

		// Show update banner if available
		if m.updateAvailable {
			updateBanner := lipgloss.NewStyle().
				Foreground(lipgloss.Color("42")). // Green
				Bold(true).
				Render(fmt.Sprintf("🆙 Update available: %s → %s (Press 'u' to update)", m.currentVersion, m.updateVersion))
			b.WriteString(updateBanner + "\n\n")
		}

		// Show Caddy warning if present
		if m.caddyWarning != "" {
			b.WriteString(warningStyle.Render(m.caddyWarning) + "\n\n")
		}

		entries := m.buildFilteredEntries()
		m.renderSessionList(&b, entries, true, m.nonPreviewSessionBudget())
		m.renderSearchBox(&b, m.width)

		return b.String()
	}

	// Preview layout: sessions on left, preview on right
	// Calculate optimal width for session list based on content
	listWidth := m.calculateOptimalListWidth()
	previewWidth := m.width - listWidth - 4 // Account for borders and margins

	// Build session list
	var sessionList strings.Builder
	sessionList.WriteString(headerStyle.Render("Sessions") + "\n\n")

	// Show update banner if available
	if m.updateAvailable {
		updateBanner := lipgloss.NewStyle().
			Foreground(lipgloss.Color("42")). // Green
			Bold(true).
			Render(fmt.Sprintf("🆙 %s → %s (u)", m.currentVersion, m.updateVersion))
		sessionList.WriteString(updateBanner + "\n\n")
	}

	// Show Caddy warning if present (condensed for preview)
	if m.caddyWarning != "" {
		condensedWarning := strings.Split(m.caddyWarning, "\n")[0] // First line only
		sessionList.WriteString(warningStyle.Render("⚠️ "+condensedWarning) + "\n\n")
	}

	// The logo (when shown) sits above the panes; subtract its height so the panes
	// are sized to fit in the remaining terminal space.
	logoLineCount := 0
	if logo != "" {
		logoLineCount = lipgloss.Height(logo) + 1 // +1 for the "\n" separator
	}
	previewPaneHeight := m.height - 6 - logoLineCount

	// previewSessionBudget() is the single source of truth for this calculation.
	sessionLineBudget := m.previewSessionBudget()

	entries := m.buildFilteredEntries()
	m.renderSessionList(&sessionList, entries, false, sessionLineBudget)
	// In preview mode, the search box renders inside the left pane which has
	// border(2) + padding(4) = 6 chars of overhead, so pass the inner width.
	m.renderSearchBox(&sessionList, listWidth-6)

	// Build preview pane
	var preview string
	if len(m.sessions) > 0 && m.cursor < len(m.sessions) {
		selected := m.sessions[m.cursor]
		preview = m.getSessionPreview(selected, previewWidth)
	} else {
		preview = dimStyle.Render("No session selected")
	}

	// Style the panes
	leftPane := sessionListStyle.Width(listWidth).Height(previewPaneHeight).Render(sessionList.String())
	rightPane := previewStyle.Width(previewWidth).Height(previewPaneHeight).Render(preview)

	// Join them horizontally with the logo on top
	if logo != "" {
		return logo + "\n" + lipgloss.JoinHorizontal(lipgloss.Top, leftPane, rightPane)
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, leftPane, rightPane)
}

func (m *model) getSessionDetails(sess sessionItem) string {
	details := fmt.Sprintf("    Branch: %s\n    Path: %s\n",
		sess.branch,
		sess.path)

	// Add git diff stats if there are any changes
	if sess.additions > 0 || sess.deletions > 0 {
		var diffParts []string
		if sess.additions > 0 {
			diffParts = append(diffParts, additionsStyle.Render(fmt.Sprintf("+%d", sess.additions)))
		}
		if sess.deletions > 0 {
			diffParts = append(diffParts, deletionsStyle.Render(fmt.Sprintf("-%d", sess.deletions)))
		}
		details += fmt.Sprintf("    Changes: %s\n", strings.Join(diffParts, " "))
	}

	if len(sess.ports) > 0 {
		details += "    Ports:"
		// Sort ports alphabetically
		var services []string
		for service := range sess.ports {
			services = append(services, service)
		}
		sort.Strings(services)
		for _, service := range services {
			details += fmt.Sprintf(" %s:%d", service, sess.ports[service])
		}
		details += "\n"
	}

	if sess.gatepostEnabled {
		state := "enforced"
		if sess.gatepostBypass {
			state = "bypass"
		}
		details += fmt.Sprintf("    Gatepost: %s\n", state)
		if sess.gatepostMode != "" || len(sess.gatepostProviders) > 0 {
			details += fmt.Sprintf("      Providers: %s via %s\n", strings.Join(sess.gatepostProviders, ","), sess.gatepostMode)
		}
		if sess.gatepostLogsURL != "" {
			details += fmt.Sprintf("      Logs: DevX web %s\n", sess.gatepostLogsURL)
		}
	}

	// Show Caddy routes (from already loaded session data)
	if len(sess.routes) > 0 {
		details += "    Routes:\n"
		// Sort routes alphabetically
		var routeServices []string
		for service := range sess.routes {
			routeServices = append(routeServices, service)
		}
		sort.Strings(routeServices)
		for _, service := range routeServices {
			url := fmt.Sprintf("http://%s", sess.routes[service])
			details += fmt.Sprintf("      %s: %s\n", service, url)
		}
	}

	return details
}

func (m *model) getSessionPreview(sess sessionItem, maxWidth int) string {
	var preview strings.Builder

	preview.WriteString(headerStyle.Render(sess.name) + "\n")

	// Always show git diff stats at the top if there are changes
	if sess.additions > 0 || sess.deletions > 0 {
		var diffParts []string
		if sess.additions > 0 {
			diffParts = append(diffParts, additionsStyle.Render(fmt.Sprintf("+%d", sess.additions)))
		}
		if sess.deletions > 0 {
			diffParts = append(diffParts, deletionsStyle.Render(fmt.Sprintf("-%d", sess.deletions)))
		}
		preview.WriteString(fmt.Sprintf("Changes: %s\n", strings.Join(diffParts, " ")))
	}

	// Show attention reason at the top if flagged
	if sess.attentionFlag {
		attentionStyle := lipgloss.NewStyle().
			Foreground(lipgloss.Color("214")). // Orange
			Bold(true)

		reasonText := fmt.Sprintf("🔔 ATTENTION: %s", sess.attentionReason)
		if !sess.attentionTime.IsZero() {
			reasonText += fmt.Sprintf(" (%s ago)", time.Since(sess.attentionTime).Round(time.Minute))
		}

		preview.WriteString(attentionStyle.Render(reasonText) + "\n\n")
	}

	// Check if tmux session exists and capture its content
	if tmuxContent := m.getTmuxSessionContent(sess.name, maxWidth); tmuxContent != "" {
		preview.WriteString(dimStyle.Render("Live tmux session:") + "\n\n")
		preview.WriteString(tmuxContent)
	} else {
		// Fallback to session details if tmux session isn't running
		preview.WriteString(dimStyle.Render("Session not running") + "\n\n")

		preview.WriteString(fmt.Sprintf("Branch: %s\n", sess.branch))

		// Add git diff stats if there are any changes
		if sess.additions > 0 || sess.deletions > 0 {
			var diffParts []string
			if sess.additions > 0 {
				diffParts = append(diffParts, fmt.Sprintf("+%d", sess.additions))
			}
			if sess.deletions > 0 {
				diffParts = append(diffParts, fmt.Sprintf("-%d", sess.deletions))
			}
			preview.WriteString(fmt.Sprintf("Changes: %s\n", strings.Join(diffParts, " ")))
		}

		preview.WriteString(fmt.Sprintf("Path: %s\n\n", sess.path))

		if len(sess.ports) > 0 {
			preview.WriteString("Ports:\n")
			// Sort ports alphabetically
			var services []string
			for service := range sess.ports {
				services = append(services, service)
			}
			sort.Strings(services)
			for _, service := range services {
				preview.WriteString(fmt.Sprintf("  %s: %d\n", service, sess.ports[service]))
			}
			preview.WriteString("\n")
		}

		// Show Caddy routes (from already loaded session data)
		if len(sess.routes) > 0 {
			preview.WriteString("Routes:\n")
			// Sort routes alphabetically
			var routeServices []string
			for service := range sess.routes {
				routeServices = append(routeServices, service)
			}
			sort.Strings(routeServices)
			for _, service := range routeServices {
				url := fmt.Sprintf("http://%s", sess.routes[service])
				preview.WriteString(fmt.Sprintf("  %s: %s\n", service, url))
			}
		}
	}

	return preview.String()
}

func (m *model) getTmuxSessionContent(sessionName string, maxWidth int) string {
	// Rate limit tmux calls per session - only update every 2 seconds
	now := time.Now()
	lastUpdate, exists := m.tmuxUpdateTimes[sessionName]
	if exists && now.Sub(lastUpdate) < 2*time.Second {
		if cached, cacheExists := m.tmuxContentCache[sessionName]; cacheExists {
			return cached
		}
	}

	// Only log tmux fetching in verbose mode, and only when session state changes
	prevExists, hadState := m.tmuxSessionStates[sessionName]
	if m.debugLevel >= 2 && (!hadState || !prevExists) {
		m.debugLogger.Printf("Fetching tmux content for session: %s", sessionName)
	}

	// Check if tmux session exists
	checkCmd := exec.Command("tmux", "has-session", "-t", "="+sessionName)
	if err := checkCmd.Run(); err != nil {
		// Cache the "session doesn't exist" result for 5 seconds to avoid spam
		noSessionResult := "Session not running"
		m.tmuxContentCache[sessionName] = noSessionResult
		m.tmuxUpdateTimes[sessionName] = now

		// Update session state and only log state changes
		prevExists, hadState := m.tmuxSessionStates[sessionName]
		m.tmuxSessionStates[sessionName] = false

		// Only log when session state changes or in verbose mode
		if m.debugMode && (!hadState || prevExists) {
			m.debugLogger.Printf("tmux session '%s' does not exist: %v", sessionName, err)
		}
		return noSessionResult
	}

	// Try to get the currently active window first
	activeCmd := exec.Command("tmux", "display-message", "-t", sessionName, "-p", "#{window_index}")
	activeOutput, err := activeCmd.Output()
	if err != nil {
		delete(m.tmuxContentCache, sessionName)
		delete(m.tmuxUpdateTimes, sessionName)
		if m.debugMode {
			m.debugLogger.Printf("Failed to get active window for session '%s': %v", sessionName, err)
		}
		return ""
	}

	windowIndex := strings.TrimSpace(string(activeOutput))
	target := fmt.Sprintf("%s:%s", sessionName, windowIndex)

	// Capture the pane content with more options
	captureCmd := exec.Command("tmux", "capture-pane", "-t", target, "-p", "-S", "-20")
	output, err := captureCmd.Output()
	if err != nil {
		// Fallback: try without the -S flag
		captureCmd = exec.Command("tmux", "capture-pane", "-t", target, "-p")
		output, err = captureCmd.Output()
		if err != nil {
			if m.debugMode {
				m.debugLogger.Printf("Failed to capture pane content for session '%s' target '%s': %v", sessionName, target, err)
			}
			return ""
		}
	}

	content := string(output)

	// Split into lines
	lines := strings.Split(content, "\n")

	// Clean up and format the content using cached regex
	var cleanLines []string
	for _, line := range lines {
		// Remove ANSI escape sequences for cleaner display
		cleaned := m.ansiRegex.ReplaceAllString(line, "")
		// Don't trim whitespace completely - preserve some formatting
		if len(strings.TrimSpace(cleaned)) > 0 {
			// Truncate line if it exceeds maxWidth, accounting for border and padding
			// The preview style has: border (2 chars) + padding (4 chars) = 6 chars total
			availableWidth := maxWidth - 6
			if availableWidth > 0 {
				// Use rune count for proper character width measurement
				runes := []rune(cleaned)
				if len(runes) > availableWidth {
					// Leave space for ellipsis
					if availableWidth > 3 {
						cleaned = string(runes[:availableWidth-3]) + "..."
					} else if availableWidth > 0 {
						cleaned = string(runes[:availableWidth])
					}
				}
			}
			cleanLines = append(cleanLines, cleaned)
		}
	}

	// Limit the number of lines to fit in preview pane
	maxLines := 25
	if len(cleanLines) > maxLines {
		cleanLines = cleanLines[len(cleanLines)-maxLines:] // Show last N lines
	}

	result := ""
	if len(cleanLines) == 0 {
		// Try to get some basic session info instead
		var debugInfo strings.Builder
		debugInfo.WriteString(fmt.Sprintf("Session: %s\n", sessionName))
		debugInfo.WriteString(fmt.Sprintf("Target: %s\n\n", target))

		// Show windows
		infoCmd := exec.Command("tmux", "list-windows", "-t", sessionName, "-F", "#{window_index}: #{window_name} (#{window_active})")
		infoOutput, err := infoCmd.Output()
		if err == nil && len(infoOutput) > 0 {
			debugInfo.WriteString("Windows:\n")
			debugInfo.WriteString(string(infoOutput))
		}

		// Show panes in current window
		panesCmd := exec.Command("tmux", "list-panes", "-t", target, "-F", "#{pane_index}: #{pane_current_command} (#{pane_active})")
		panesOutput, err := panesCmd.Output()
		if err == nil && len(panesOutput) > 0 {
			debugInfo.WriteString("\nPanes:\n")
			debugInfo.WriteString(string(panesOutput))
		}

		debugInfo.WriteString(fmt.Sprintf("\nRaw content length: %d", len(content)))
		debugInfo.WriteString(fmt.Sprintf("\nRaw lines: %d", len(lines)))

		result = debugInfo.String()
	} else {
		result = strings.Join(cleanLines, "\n")
	}

	// Cache the result, update timestamp, and mark session as existing
	m.tmuxContentCache[sessionName] = result
	m.tmuxUpdateTimes[sessionName] = now
	m.tmuxSessionStates[sessionName] = true

	return result
}

// getGitDiffStats fetches git diff statistics for a session's branch compared to its base branch
// Deprecated: replaced by computeGitStats; remove unused legacy function
// getGitDiffStats was replaced by computeGitStats; removed to satisfy linters.

func (m *model) calculateOptimalListWidth() int {
	if len(m.sessions) == 0 {
		return 30 // Minimum width for empty list
	}

	// Find the longest session name
	maxNameLength := 0
	for _, sess := range m.sessions {
		nameLength := len(sess.name)
		if nameLength > maxNameLength {
			maxNameLength = nameLength
		}
	}

	// Add padding for cursor (2) + borders (4) + some margin (4)
	optimalWidth := maxNameLength + 10

	// Set reasonable bounds
	minWidth := 25
	maxWidth := m.width / 3 // Don't take more than 1/3 of screen

	if optimalWidth < minWidth {
		return minWidth
	}
	if optimalWidth > maxWidth {
		return maxWidth
	}

	return optimalWidth
}

func (m *model) refreshPreview() tea.Cmd {
	return tea.Tick(time.Millisecond*500, func(t time.Time) tea.Msg {
		return refreshPreviewMsg{}
	})
}

func (m *model) refreshSessions() tea.Cmd {
	return tea.Tick(time.Second*2, func(t time.Time) tea.Msg {
		return refreshSessionsMsg{}
	})
}

// statsKey builds a cache key for a repo path and branch
func (m *model) statsKey(path, branch string) string {
	return path + "|" + branch
}

// getBaseBranchCached resolves the base branch for a repo with caching
func (m *model) getBaseBranchCached(sessionPath string) (string, error) {
	// Do not access shared caches from background goroutines; perform a direct check.
	baseBranches := []string{"main", "master", "origin/main", "origin/master"}
	for _, candidate := range baseBranches {
		checkCmd := exec.Command("git", "rev-parse", "--verify", candidate)
		checkCmd.Dir = sessionPath
		if err := checkCmd.Run(); err == nil {
			return candidate, nil
		}
	}
	return "", nil
}

// computeGitStats runs git and totals additions/deletions with base-branch memoization
func (m *model) computeGitStats(sessionPath, branch string) (int, int, error) {
	if branch == "" {
		// No-worktree sessions have no branch (and no repository of their own).
		return 0, 0, nil
	}
	if _, err := os.Stat(sessionPath); os.IsNotExist(err) {
		return 0, 0, nil
	}

	baseBranch, err := m.getBaseBranchCached(sessionPath)
	if err != nil {
		return 0, 0, err
	}
	if baseBranch == "" || branch == baseBranch {
		return 0, 0, nil
	}

	cmd := exec.Command("git", "diff", "--numstat", fmt.Sprintf("%s...HEAD", baseBranch))
	cmd.Dir = sessionPath
	output, err := cmd.Output()
	if err != nil {
		if m.debugMode {
			m.debugLogger.Printf("Failed to get git diff stats for %s: %v", sessionPath, err)
		}
		return 0, 0, nil
	}

	var totalAdditions, totalDeletions int
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) >= 2 {
			if additions := strings.TrimSpace(parts[0]); additions != "-" {
				if add, err := strconv.Atoi(additions); err == nil {
					totalAdditions += add
				}
			}
			if deletions := strings.TrimSpace(parts[1]); deletions != "-" {
				if del, err := strconv.Atoi(deletions); err == nil {
					totalDeletions += del
				}
			}
		}
	}
	return totalAdditions, totalDeletions, nil
}

// queueGitStats returns a Cmd that computes stats and emits a gitStatsMsg
func (m *model) queueGitStats(path, branch, sessionName string) tea.Cmd {
	key := m.statsKey(path, branch)
	return func() tea.Msg {
		add, del, _ := m.computeGitStats(path, branch)
		return gitStatsMsg{key: key, additions: add, deletions: del, sessionName: sessionName}
	}
}

func (m *model) checkCaddyHealth() tea.Cmd {
	return func() tea.Msg {
		// Load sessions
		store, err := session.LoadSessions()
		if err != nil {
			return caddyHealthMsg{warning: "Failed to load sessions for Caddy check"}
		}

		// Load project registry
		registry, err := config.LoadProjectRegistry()
		if err != nil {
			return caddyHealthMsg{warning: "Failed to load projects for Caddy check"}
		}

		// Convert sessions to format needed by health check
		sessionInfos := make(map[string]*caddy.SessionInfo)
		for name, sess := range store.Sessions {
			info := &caddy.SessionInfo{
				Name:      name,
				Ports:     sess.Ports,
				LocalOnly: sess.IsLocalOnly(),
			}

			// Find project alias if session is in a project
			for alias, project := range registry.Projects {
				if sess.ProjectPath == project.Path {
					info.ProjectAlias = alias
					break
				}
			}

			sessionInfos[name] = info
		}

		// Perform health check
		result, err := caddy.CheckCaddyHealth(sessionInfos)
		if err != nil {
			return caddyHealthMsg{warning: fmt.Sprintf("Caddy health check failed: %v", err)}
		}

		// Generate warning message if issues found
		var warning string
		if !result.CaddyRunning {
			warning = "Caddy is not running. Session hostnames won't work."
		} else if result.RoutesNeeded > result.RoutesExisting {
			missing := result.RoutesNeeded - result.RoutesExisting
			warning = fmt.Sprintf("%d Caddy routes are missing. Run 'devx caddy check --fix' to repair.", missing)
		}

		return caddyHealthMsg{warning: warning}
	}
}

func (m *model) checkForUpdates() tea.Msg {
	info, err := update.CheckForUpdates()
	if err != nil {
		// Silently fail - update checks shouldn't interrupt the UI
		return updateAvailableMsg{
			available:      false,
			currentVersion: version.Version,
			latestVersion:  "",
		}
	}

	return updateAvailableMsg{
		available:      info.Available,
		currentVersion: info.CurrentVersion,
		latestVersion:  info.LatestVersion,
	}
}

func (m *model) createView() string {
	agentName := m.effectiveCreateAgent()
	agentLine := "  Agent:        " + agentName
	if agent, ok := config.Agents()[agentName]; ok { // owner config is cached
		agentLine = "  Agent:        " + agent.Label
		if m.createYolo {
			agentLine += " (no permission prompts)"
		}
	}
	return headerStyle.Render("Create New Session") + "\n\n" +
		"  Session name: " + m.textInput.View() + "\n" +
		agentLine + "\n\n" +
		dimStyle.Render("  Enter create • Tab/Shift+Tab change agent • Ctrl+Y toggle permission prompts • Esc cancel")
}

// effectiveCreateAgent is the agent the create view will use: the one picked
// with Tab, else the selected project's default_agent, else the global one.
func (m *model) effectiveCreateAgent() string {
	if m.createAgent != "" {
		return m.createAgent
	}
	if m.createDefaultAgent != "" && m.createDefaultAgentProject == m.selectedProject {
		return m.createDefaultAgent
	}
	m.createDefaultAgent = m.resolveCreateDefaultAgent()
	m.createDefaultAgentProject = m.selectedProject
	return m.createDefaultAgent
}

func (m *model) resolveCreateDefaultAgent() string {
	projectAgent := ""
	if m.selectedProject != "" {
		if registry, err := config.LoadProjectRegistry(); err == nil {
			if proj, err := registry.GetProject(m.selectedProject); err == nil {
				if cfg, err := config.GetProjectConfig(proj.Path); err == nil && cfg != nil {
					projectAgent = cfg.DefaultAgent
				}
			}
		}
	}
	name := config.ResolveAgentName("", projectAgent)
	if _, ok := config.Agents()[name]; !ok {
		return config.DefaultAgentName
	}
	return name
}

func cycleAgent(current string, forward bool) string {
	names := config.AgentNames()
	if len(names) == 0 {
		return current
	}
	idx := 0
	for i, name := range names {
		if name == current {
			idx = i
			break
		}
	}
	if forward {
		idx = (idx + 1) % len(names)
	} else {
		idx = (idx - 1 + len(names)) % len(names)
	}
	return names[idx]
}

func agentHasYolo(name string) bool {
	return config.Agents()[name].YoloCommand != ""
}

func (m *model) renameView() string {
	sessName := ""
	if len(m.sessions) > 0 && m.cursor < len(m.sessions) {
		sessName = m.sessions[m.cursor].name
	}
	return headerStyle.Render("Rename: "+sessName) + "\n\n" +
		"  Display name: " + m.textInput.View() + "\n\n" +
		dimStyle.Render("  Press Enter to save, Esc to cancel")
}

func (m *model) confirmView() string {
	return headerStyle.Render("Confirm") + "\n\n" +
		"  " + m.confirmMsg + "\n"
}

func (m *model) askApprovalView() string {
	if m.pendingAsk == nil {
		return headerStyle.Render("Pending Ask") + "\n\n  No pending asks.\n"
	}
	req := m.pendingAsk
	return headerStyle.Render("Pending DevX Ask Approval") + "\n\n" +
		fmt.Sprintf("  Session %q wants to ask %q:\n\n", req.FromSession, req.ToSession) +
		"  " + strings.ReplaceAll(req.Question, "\n", "\n  ") + "\n\n" +
		dimStyle.Render("  Approving runs the configured responder command in the target worktree.") + "\n"
}

func (m *model) hostnamesView() string {
	if len(m.hostnames) == 0 {
		return headerStyle.Render("Caddy Hostnames") + "\n\n" +
			"  No hostnames found.\n"
	}

	var b strings.Builder
	b.WriteString(headerStyle.Render("Caddy Hostnames") + "\n\n")

	for i, hostname := range m.hostnames {
		cursor := "  "
		if i == m.hostnameCursor {
			cursor = "> "
		}

		url := fmt.Sprintf("http://%s", hostname)
		b.WriteString(fmt.Sprintf("%s%s\n", cursor, url))
	}

	return b.String()
}

func (m *model) projectSelectView() string {
	if len(m.projects) == 0 {
		return headerStyle.Render("Select Project") + "\n\n" +
			"  No projects found.\n" +
			"  Use 'devx project add' to register projects.\n"
	}

	var b strings.Builder
	b.WriteString(headerStyle.Render("Select Project") + "\n\n")

	for i, project := range m.projects {
		cursor := "  "
		if i == m.projectCursor {
			cursor = "> "
		}

		// Add number shortcut for first 9 items
		numberPrefix := ""
		if i < 9 {
			numberPrefix = fmt.Sprintf("%d. ", i+1)
		} else {
			numberPrefix = "   " // Maintain alignment
		}

		description := project.description
		if description == "" {
			description = project.path
		}

		b.WriteString(fmt.Sprintf("%s%s%s (%s)\n", cursor, numberPrefix, project.name, project.alias))
		b.WriteString(fmt.Sprintf("    %s\n", description))
		if i < len(m.projects)-1 {
			b.WriteString("\n")
		}
	}

	return b.String()
}

// sessionIndexByName returns the index of a session in m.sessions, or -1.
func (m *model) sessionIndexByName(name string) int {
	for i, s := range m.sessions {
		if s.name == name {
			return i
		}
	}
	return -1
}

func (m *model) startSessionCreation() tea.Cmd {
	// Load projects to see if we need to show project selection
	return func() tea.Msg {
		registry, err := config.LoadProjectRegistry()
		if err != nil {
			return errMsg{err}
		}

		// If no projects or only one project, go directly to session creation
		if len(registry.Projects) <= 1 {
			for alias := range registry.Projects {
				m.selectedProject = alias
				break
			}
			return sessionCreationStartedMsg{}
		}

		// Multiple projects, need to show selection first
		return projectSelectionNeededMsg{}
	}
}

func (m *model) attachSession(name string) tea.Cmd {
	return func() tea.Msg {
		m.debugLogger.Printf("Attempting to attach to session: %s", name)

		// First, let's validate the session exists and check its state
		store, err := session.LoadSessions()
		if err != nil {
			m.debugLogger.Printf("Failed to load sessions: %v", err)
			return errMsg{fmt.Errorf("failed to load sessions: %w", err)}
		}

		sess, exists := store.Sessions[name]
		if !exists {
			m.debugLogger.Printf("Session '%s' not found in metadata", name)
			return errMsg{fmt.Errorf("session '%s' not found", name)}
		}

		m.debugLogger.Printf("Session '%s' found - Path: %s, Branch: %s, ProjectAlias: %s",
			name, sess.Path, sess.Branch, sess.ProjectAlias)

		// Check if the worktree path exists
		if _, err := os.Stat(sess.Path); os.IsNotExist(err) {
			m.debugLogger.Printf("Session '%s' worktree path does not exist: %s", name, sess.Path)
			return errMsg{fmt.Errorf("session '%s' worktree missing at %s", name, sess.Path)}
		}

		// Check if tmux session is already running
		checkCmd := exec.Command("tmux", "has-session", "-t", "="+name)
		tmuxExists := checkCmd.Run() == nil
		m.debugLogger.Printf("Session '%s' tmux status: exists=%t", name, tmuxExists)

		// RecordAttach and AssignSlot are handled by the CLI command
		// (devx session attach), so we don't duplicate them here.

		cmd := attachCmd(name)
		m.debugLogger.Printf("Running attach command: %s %v", cmd.Path, cmd.Args)

		return tea.ExecProcess(cmd, func(err error) tea.Msg {
			if err != nil {
				m.debugLogger.Printf("Failed to attach to session '%s': %v", name, err)
				// Try to get more details about the failure
				if exitError, ok := err.(*exec.ExitError); ok {
					m.debugLogger.Printf("Exit code: %d, Stderr: %s", exitError.ExitCode(), string(exitError.Stderr))
				}
				return errMsg{fmt.Errorf("failed to attach to session '%s': %w", name, err)}
			}
			m.debugLogger.Printf("Successfully attached to session: %s", name)
			// Reload sessions to update the TUI with cleared flags
			return refreshSessionsMsg{}
		})()
	}
}

func (m *model) createSession(name string) tea.Cmd {
	// Read model state now: the returned command runs on another goroutine.
	project, agent, yolo := m.selectedProject, m.createAgent, m.createYolo
	m.createAgent, m.createYolo, m.createDefaultAgent = "", false, ""
	return func() tea.Msg {
		m.debugLogger.Printf("Creating session '%s' with project '%s' agent '%s'", name, project, agent)

		// Run the create command with project if selected
		cmd := createCmd(name, project, agent, yolo)
		m.debugLogger.Printf("Running command: %s %v", cmd.Path, cmd.Args)
		m.debugLogger.Printf("Working directory: %s", cmd.Dir)

		// Capture output for better error reporting
		output, err := cmd.CombinedOutput()
		if err != nil {
			// Log the full error details
			m.debugLogger.Printf("Session creation failed for '%s': %v", name, err)
			m.debugLogger.Printf("Command output: %s", string(output))

			// Include the command output in the error message
			errorMessage := fmt.Sprintf("failed to create session '%s': %v", name, err)
			if len(output) > 0 {
				// Clean up the output to make it more readable
				outputStr := strings.TrimSpace(string(output))
				errorMessage += fmt.Sprintf("\n\nCommand output:\n%s", outputStr)
			}
			return errMsg{fmt.Errorf("%s", errorMessage)}
		} else {
			m.debugLogger.Printf("Session '%s' created successfully", name)
			m.debugLogger.Printf("Command output: %s", string(output))
		}

		return sessionCreatedMsg{sessionName: name}
	}
}

func (m *model) deleteSession(name string) tea.Cmd {
	return func() tea.Msg {
		// Run the delete command
		cmd := deleteCmd(name)
		if err := cmd.Run(); err != nil {
			return errMsg{err}
		}
		return sessionDeletedMsg{}
	}
}

func attachCmd(name string) *exec.Cmd {
	cmd := exec.Command("devx", "session", "attach", name)
	// Set environment for debugging
	cmd.Env = append(os.Environ(), "DEVX_SESSION_DEBUG=1")
	return cmd
}

func createCmd(name, project, agent string, yolo bool) *exec.Cmd {
	args := []string{"session", "create", name}
	if project != "" {
		args = append(args, "--project", project)
	}
	if agent != "" {
		args = append(args, "--agent", agent)
	}
	if yolo {
		args = append(args, "--yolo")
	}
	cmd := exec.Command("devx", args...)

	// If a project is specified, we should run from the project's directory
	if project != "" {
		// Load project registry to get project path
		registry, err := config.LoadProjectRegistry()
		if err == nil {
			if proj, err := registry.GetProject(project); err == nil {
				cmd.Dir = proj.Path
			}
		}
	} else {
		// Otherwise, check if we're in a git repo
		gitRoot := findGitRoot()
		if gitRoot != "" {
			cmd.Dir = gitRoot
		}
	}

	// Set environment variables that might help with debugging
	cmd.Env = append(os.Environ(), "DEVX_SESSION_DEBUG=1")

	return cmd
}

func findGitRoot() string {
	// Start from current directory
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}

	// Walk up the directory tree looking for .git
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			// Reached root without finding .git
			break
		}
		dir = parent
	}

	return ""
}

func deleteCmd(name string) *exec.Cmd {
	return exec.Command("devx", "session", "rm", name, "--force")
}

func (m *model) openRoutes(sessionName string) tea.Cmd {
	return func() tea.Msg {
		store, err := session.LoadSessions()
		if err != nil {
			return errMsg{err}
		}

		sess, exists := store.Sessions[sessionName]
		if !exists || len(sess.Routes) == 0 {
			return errMsg{fmt.Errorf("no routes found for session '%s'", sessionName)}
		}

		// Open all routes in the default browser
		for _, hostname := range sess.Routes {
			url := fmt.Sprintf("http://%s", hostname)
			if err := openURL(url); err != nil {
				return errMsg{fmt.Errorf("failed to open %s: %w", url, err)}
			}
		}

		return nil
	}
}

func openURL(url string) error {
	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		return fmt.Errorf("unsupported platform")
	}

	return cmd.Start()
}

func (m *model) editInEditor(sessionName string) tea.Cmd {
	return func() tea.Msg {
		store, err := session.LoadSessions()
		if err != nil {
			return errMsg{err}
		}

		sess, exists := store.Sessions[sessionName]
		if !exists {
			return errMsg{fmt.Errorf("session '%s' not found", sessionName)}
		}

		// Launch editor using the existing session functionality
		err = session.LaunchEditorForSession(sessionName, sess.WorkingDir())
		if err != nil {
			return errMsg{fmt.Errorf("failed to launch editor: %w", err)}
		}

		return nil
	}
}

func approvePendingAsk(req *ask.Request, always bool) tea.Cmd {
	return func() tea.Msg {
		if req == nil {
			return askHandledMsg{status: "approval skipped"}
		}
		var updated *ask.Request
		var err error
		if always {
			updated, err = ask.NewStore().ApproveAlwaysAndExecute(context.Background(), req.ID, ask.Policy{})
		} else {
			updated, err = ask.NewStore().ApproveAndExecute(context.Background(), req.ID, ask.Policy{})
		}
		if err != nil {
			return errMsg{err}
		}
		return askHandledMsg{status: updated.Status}
	}
}

func denyPendingAsk(req *ask.Request) tea.Cmd {
	return func() tea.Msg {
		if req == nil {
			return askHandledMsg{status: "deny skipped"}
		}
		fresh, err := ask.NewStore().Deny(req.ID)
		if err != nil {
			return errMsg{err}
		}
		return askHandledMsg{status: fresh.Status}
	}
}

func (m *model) loadHostnames(sessionName string) tea.Cmd {
	return func() tea.Msg {
		store, err := session.LoadSessions()
		if err != nil {
			return errMsg{err}
		}

		var hostnames []string

		if sessionName != "" {
			// Show routes for the selected session only
			if sess, exists := store.Sessions[sessionName]; exists {
				for _, hostname := range sess.Routes {
					hostnames = append(hostnames, hostname)
				}
			}
		} else {
			// Show all stored hostnames across sessions
			hostnameSet := make(map[string]bool)
			for _, sess := range store.Sessions {
				for _, hostname := range sess.Routes {
					hostnameSet[hostname] = true
				}
			}
			for hostname := range hostnameSet {
				hostnames = append(hostnames, hostname)
			}
		}

		sort.Strings(hostnames)
		return hostnamesLoadedMsg{hostnames: hostnames}
	}
}

func (m *model) openHostname(hostname string) tea.Cmd {
	return func() tea.Msg {
		url := fmt.Sprintf("http://%s", hostname)
		if err := openURL(url); err != nil {
			return errMsg{fmt.Errorf("failed to open %s: %w", url, err)}
		}
		return nil
	}
}

func (m *model) projectManagementView() string {
	var b strings.Builder
	b.WriteString(headerStyle.Render("Project Management") + "\n\n")

	// Show status message if present
	if m.statusMsg != "" {
		b.WriteString(lipgloss.NewStyle().
			Foreground(lipgloss.Color("70")).
			Render(m.statusMsg) + "\n\n")
	}

	if len(m.projects) == 0 {
		b.WriteString("  No projects registered.\n\n")
		b.WriteString("  Press 'c' to add a project.\n")
		return b.String()
	}

	// List projects with session counts
	for i, project := range m.projects {
		cursor := "  "
		if i == m.projectCursor {
			cursor = "> "
		}

		// Count sessions for this project
		sessionCount := 0
		for _, sess := range m.sessions {
			if sess.projectAlias == project.alias {
				sessionCount++
			}
		}

		b.WriteString(fmt.Sprintf("%s%s (%s)\n", cursor, project.name, project.alias))
		b.WriteString(fmt.Sprintf("    Path: %s\n", project.path))
		b.WriteString(fmt.Sprintf("    Sessions: %d\n", sessionCount))
		if project.description != "" {
			b.WriteString(fmt.Sprintf("    %s\n", project.description))
		}
		if i < len(m.projects)-1 {
			b.WriteString("\n")
		}
	}

	return b.String()
}

func (m *model) projectAddView() string {
	return headerStyle.Render("Add Project") + "\n\n" +
		"  Project path: " + m.textInput.View() + "\n\n" +
		dimStyle.Render("  Enter the path to a git repository") + "\n" +
		dimStyle.Render("  Press Enter to add, Esc to cancel")
}

func (m *model) loadProjectsForManagement() tea.Cmd {
	return func() tea.Msg {
		registry, err := config.LoadProjectRegistry()
		if err != nil {
			return errMsg{err}
		}

		// Also load sessions to get counts
		store, err := session.LoadSessions()
		if err != nil {
			return errMsg{err}
		}
		m.sessions = nil
		for _, sess := range store.Sessions {
			m.sessions = append(m.sessions, sessionItem{
				name:         sess.Name,
				projectAlias: sess.ProjectAlias,
			})
		}

		var projects []projectItem
		for alias, project := range registry.Projects {
			projects = append(projects, projectItem{
				alias:       alias,
				name:        project.Name,
				path:        project.Path,
				description: project.Description,
			})
		}

		// Sort projects by name
		sort.Slice(projects, func(i, j int) bool {
			return projects[i].name < projects[j].name
		})

		return projectsLoadedMsg{projects: projects}
	}
}

func (m *model) addProject(path string) tea.Cmd {
	return func() tea.Msg {
		// Expand tilde if present
		if strings.HasPrefix(path, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return errMsg{fmt.Errorf("failed to get home directory: %w", err)}
			}
			path = filepath.Join(home, path[2:])
		}

		// Validate path exists
		absPath, err := filepath.Abs(path)
		if err != nil {
			return errMsg{fmt.Errorf("invalid path: %w", err)}
		}

		// Check if directory exists
		if info, err := os.Stat(absPath); err != nil {
			if os.IsNotExist(err) {
				return errMsg{fmt.Errorf("directory does not exist: %s", absPath)}
			}
			return errMsg{fmt.Errorf("failed to access directory: %w", err)}
		} else if !info.IsDir() {
			return errMsg{fmt.Errorf("path is not a directory: %s", absPath)}
		}

		// Check if it's a git repository
		gitPath := filepath.Join(absPath, ".git")
		if _, err := os.Stat(gitPath); err != nil {
			return errMsg{fmt.Errorf("not a git repository: %s\nPlease ensure the directory contains a .git folder", absPath)}
		}

		// Check for devx config
		configNote := ""
		devxConfigPath := filepath.Join(absPath, ".devx", "config.yaml")
		if _, err := os.Stat(devxConfigPath); os.IsNotExist(err) {
			configNote = " (using defaults - no .devx/config.yaml found)"
		}

		// Get project name from directory
		projectName := filepath.Base(absPath)

		// Generate alias (lowercase, no spaces)
		alias := strings.ToLower(strings.ReplaceAll(projectName, " ", "-"))

		// Add to registry
		registry, err := config.LoadProjectRegistry()
		if err != nil {
			return errMsg{err}
		}

		project := &config.Project{
			Name: projectName,
			Path: absPath,
		}

		if err := registry.AddProject(alias, project); err != nil {
			return errMsg{err}
		}

		// Return success message
		return projectAddedMsg{
			name:       projectName,
			alias:      alias,
			path:       absPath,
			configNote: configNote,
		}
	}
}

// Performance monitoring methods

func (m *model) logMemoryStats() {
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)

	m.memStatsCount++

	// Calculate differences from last measurement
	allocDiff := int64(memStats.Alloc) - int64(m.lastMemStats.Alloc)
	totalAllocDiff := int64(memStats.TotalAlloc) - int64(m.lastMemStats.TotalAlloc)
	numGCDiff := memStats.NumGC - m.lastMemStats.NumGC

	m.debugLogger.Printf("Memory Stats #%d (Updates: %d):", m.memStatsCount, m.updateCount)
	m.debugLogger.Printf("  Current Alloc: %d bytes (Δ%+d)", memStats.Alloc, allocDiff)
	m.debugLogger.Printf("  Total Alloc: %d bytes (Δ%+d)", memStats.TotalAlloc, totalAllocDiff)
	m.debugLogger.Printf("  Sys: %d bytes", memStats.Sys)
	m.debugLogger.Printf("  NumGC: %d (Δ%d)", memStats.NumGC, numGCDiff)
	m.debugLogger.Printf("  Preview rate: %.1f/s, Session rate: %.1f/s",
		1.0/time.Since(m.lastPreviewRefresh).Seconds(),
		1.0/time.Since(m.lastSessionRefresh).Seconds())
	m.debugLogger.Printf("  Goroutines: %d", runtime.NumGoroutine())

	// Store current stats for next comparison
	m.lastMemStats = memStats
}

func (m *model) initClaudeHooks() tea.Cmd {
	return func() tea.Msg {
		// Get current working directory
		projectPath, err := os.Getwd()
		if err != nil {
			return claudeHooksMsg{
				success: false,
				message: fmt.Sprintf("Failed to get current directory: %v", err),
			}
		}

		// Check if hooks are already installed
		hooksInstalled, err := claude.CheckHooksStatus(projectPath)
		if err != nil {
			return claudeHooksMsg{
				success: false,
				message: fmt.Sprintf("Failed to check hooks status: %v", err),
			}
		}

		if hooksInstalled {
			return claudeHooksMsg{
				success: true,
				message: "Claude hooks are already installed and configured correctly",
			}
		}

		// Install the hooks
		result, err := claude.InstallHooks(projectPath, false, true)
		if err != nil {
			return claudeHooksMsg{
				success: false,
				message: fmt.Sprintf("Failed to install hooks: %v", err),
			}
		}

		var message string
		if result.Created {
			message = "Claude hooks installed successfully"
		} else if result.Updated {
			message = "Claude hooks updated successfully"
		} else {
			message = result.Message
		}

		return claudeHooksMsg{
			success: true,
			message: message,
		}
	}
}
