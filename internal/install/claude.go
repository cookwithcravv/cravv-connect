package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/cookwithcravv/cravv-connect/internal/shellarg"
)

// claudeHookEvents are the Claude Code hook events cravv-connect uses.
var claudeHookEvents = []string{"UserPromptSubmit", "Stop"}

// claudeHookTimeout is the per-hook timeout in seconds (the hook itself gives
// up after 2 seconds).
const claudeHookTimeout = 5

// Claude installs into Claude Code: the MCP server through the `claude` CLI
// (user scope), the Stop and UserPromptSubmit hooks and the allow rules in
// ~/.claude/settings.json, and the /cravv skill in ~/.claude/skills/cravv.
type Claude struct {
	Home     string
	Run      Runner
	LookPath func(string) (string, error)
	// ConfigDir is CLAUDE_CONFIG_DIR when set: where Claude Code keeps
	// .claude.json instead of the home folder.
	ConfigDir string
	// GOOS is the system to install for ("" is this one). Windows differs in
	// the hooks, the allow rules, the skill and a missing claude command.
	GOOS string
}

func (c *Claude) goos() string {
	if c.GOOS != "" {
		return c.GOOS
	}
	return runtime.GOOS
}

func (c *Claude) windows() bool { return c.goos() == "windows" }

// ErrClaudeNotFound means the claude command, which registers the MCP
// server, is not on PATH.
var ErrClaudeNotFound = errors.New("claude CLI not found on PATH; install Claude Code first, or see docs/agents.md for manual setup")

// errClaudeScript means claude is a .cmd or .bat file that cannot be given
// cravv-connect's path.
var errClaudeScript = errors.New("the claude command is a .cmd script, which cannot take a path with any of " + cmdSpecial)

// cmdSpecial are the characters cmd.exe acts on in the arguments of a .cmd
// or .bat file: it would register a cut or changed path.
const cmdSpecial = "& | < > ^ % !"

// ManualEntryError reports an install on Windows that could not use the
// claude command to add the MCP server: the hooks, the allow rules and the
// skill are in place, and the user has to add the server. It wraps the
// reason, for example ErrClaudeNotFound (only the VS Code extension is
// there).
type ManualEntryError struct {
	Reason error
	File   string // the file to add Entry to, as the user would type it
	Entry  string // the JSON to add
}

func (e *ManualEntryError) Error() string {
	reason := "the claude command is not on PATH"
	if !errors.Is(e.Reason, ErrClaudeNotFound) {
		reason = e.Reason.Error()
	}
	return reason + ", so the MCP server could not be added. The hooks, the allow rules and the /cravv skill are in place. " +
		"Add this to " + e.File + " (if the file already has \"mcpServers\", add or replace only the \"" + ServerName + "\" part in it):\n\n" + e.Entry
}

func (e *ManualEntryError) Unwrap() error { return e.Reason }

func (c *Claude) Name() string { return "claude" }

func (c *Claude) settingsPath() string { return filepath.Join(c.Home, ".claude", "settings.json") }

func (c *Claude) Detect() bool {
	if _, err := c.LookPath("claude"); err == nil {
		return true
	}
	return dirExists(filepath.Join(c.Home, ".claude"))
}

// Install is InstallWith the default options.
func (c *Claude) Install(ctx context.Context, bin string) error {
	return c.InstallWith(ctx, bin, Options{})
}

// InstallWith registers the MCP server, merges the hooks and allow rules
// and writes the /cravv skill. It adds the server first; only if that fails
// (usually because an entry already exists, for example with an old binary
// path) does it remove the entry and add it again, so a working
// registration is never removed when adding is impossible. Running it again
// with the same options changes nothing. On Windows a claude command that is
// missing or cannot take bin's path does not stop it: everything else is
// installed and the error is a *ManualEntryError, unless the user already
// added the server.
func (c *Claude) InstallWith(ctx context.Context, bin string, o Options) error {
	if o.AllowSend && o.NoAllowSend {
		return errors.New("--allow-send and --no-allow-send cannot be used together")
	}
	byHand := c.claudeUnusable(bin)
	if byHand != nil && !c.windows() {
		return byHand
	}
	if byHand == nil {
		if err := c.addServer(ctx, bin); err != nil {
			return err
		}
	} else if sameWindowsPath(c.registeredCommand(), bin) {
		byHand = nil // the user already added it
	}
	added, err := c.loadAllowState()
	if err != nil {
		return err
	}
	if err := c.editSettings(func(s map[string]any) {
		c.setHooks(s, bin)
		added = setClaudeAllow(s, c.allowRules(bin, o.AllowSend), added, o.NoAllowSend)
	}); err != nil {
		return err
	}
	if err := c.saveAllowState(added); err != nil {
		return err
	}
	if err := c.writeSkill(); err != nil {
		return err
	}
	if byHand != nil {
		return c.manualEntry(bin, byHand)
	}
	return nil
}

// claudeUnusable says why the claude command cannot register bin (nil when
// it can). npm installs claude on Windows as a .cmd file, which cmd.exe
// runs. Only `mcp add` passes a path; `mcp remove` has fixed words.
func (c *Claude) claudeUnusable(bin string) error {
	claude, err := c.LookPath("claude")
	if err != nil {
		return ErrClaudeNotFound
	}
	if c.windows() {
		ext := strings.ToLower(filepath.Ext(claude))
		if (ext == ".cmd" || ext == ".bat") && strings.ContainsAny(bin, strings.ReplaceAll(cmdSpecial, " ", "")) {
			return errClaudeScript
		}
	}
	return nil
}

// sameWindowsPath compares two spellings of a Windows path.
func sameWindowsPath(a, b string) bool {
	slashes := func(p string) string { return strings.ReplaceAll(p, `\`, "/") }
	return strings.EqualFold(slashes(a), slashes(b))
}

// addServer registers the MCP server with the claude command.
func (c *Claude) addServer(ctx context.Context, bin string) error {
	add := []string{"mcp", "add", "--scope", "user", ServerName, "--", bin, "mcp"}
	if _, err := c.Run.Run(ctx, "claude", add...); err != nil {
		if _, rmErr := c.Run.Run(ctx, "claude", "mcp", "remove", "--scope", "user", ServerName); rmErr != nil {
			return fmt.Errorf("claude mcp add failed and there was no entry to replace: %w", err)
		}
		if _, err := c.Run.Run(ctx, "claude", add...); err != nil {
			return fmt.Errorf("the old %s MCP entry was removed but adding the new one failed: %w; "+
				"run `claude %s` yourself, then run this install again", ServerName, err, strings.Join(add, " "))
		}
	}
	return nil
}

// manualEntry is the *ManualEntryError for bin: what `claude mcp add` would
// have written, and where.
func (c *Claude) manualEntry(bin string, reason error) error {
	entry, err := indentJSON(map[string]any{"mcpServers": map[string]any{
		ServerName: struct {
			Type    string   `json:"type"`
			Command string   `json:"command"`
			Args    []string `json:"args"`
		}{"stdio", bin, []string{"mcp"}},
	}})
	if err != nil {
		return err
	}
	return &ManualEntryError{Reason: reason, File: c.shownUserConfig(), Entry: strings.TrimSpace(string(entry))}
}

// shownUserConfig is claudeUserConfig as a Windows user would type it.
func (c *Claude) shownUserConfig() string {
	if c.ConfigDir != "" {
		return c.claudeUserConfig()
	}
	return `%USERPROFILE%\.claude.json`
}

// EntryLeftError reports an uninstall on Windows that removed everything but
// the MCP server entry, which only the claude command takes out.
type EntryLeftError struct {
	Reason string // why the claude command failed
	File   string // the file the entry is in, as the user would type it
}

func (e *EntryLeftError) Error() string {
	return e.Reason + ", so the MCP server entry is still there. The hooks, the allow rules and the /cravv skill are removed. " +
		"To remove the entry, delete the \"" + ServerName + "\" part of \"mcpServers\" in " + e.File
}

// Uninstall removes the MCP server, our hook entries, the skill and only
// the allow rules we added. If the MCP server entry stays, that is an
// *EntryLeftError on Windows, where the VS Code extension alone has no claude
// command.
func (c *Claude) Uninstall(ctx context.Context) error {
	reason := "the claude command is not on PATH"
	if _, err := c.LookPath("claude"); err == nil {
		reason = "the claude command failed"
		_, _ = c.Run.Run(ctx, "claude", "mcp", "remove", "--scope", "user", ServerName)
	}
	if err := c.uninstallFiles(); err != nil {
		return err
	}
	if c.windows() && c.mcpRegistered() {
		return &EntryLeftError{Reason: reason, File: c.shownUserConfig()}
	}
	return nil
}

// uninstallFiles removes what Install writes itself.
func (c *Claude) uninstallFiles() error {
	if err := c.removeSkill(); err != nil {
		return err
	}
	added, err := c.loadAllowState()
	if err != nil {
		return err
	}
	if _, err := os.Stat(c.settingsPath()); errors.Is(err, os.ErrNotExist) {
		return c.removeAllowState()
	}
	if err := c.editSettings(func(s map[string]any) {
		c.removeHooks(s)
		removeClaudeAllow(s, func(r string) bool { return slices.Contains(added, r) })
	}); err != nil {
		return err
	}
	return c.removeAllowState()
}

// IntegrationVersion is the version of what InstallWith puts into Claude
// Code (the MCP server entry, the hooks, the allow rules and the /cravv
// skill). Bump it when any of them changes, so `setup` updates an older
// install without asking. It is recorded in the allow-rules state file.
const IntegrationVersion = 2

// integration is what is in place in Claude Code.
type integration struct {
	mcp, hooks bool
	skillOK    bool // our skill as this version writes it, or one the user wrote
	ourSkill   bool // a skill file of ours, of any version
	staleSkill bool // a skill file of ours that is not this version's
	version    int  // from the state file (0: none, or from before versions)
}

func (c *Claude) inspect() integration {
	var in integration
	in.mcp = c.mcpRegistered()
	in.hooks = c.hooksPresent()
	if b, err := os.ReadFile(c.skillPath()); err == nil {
		ours := strings.Contains(string(b), skillMarker)
		in.ourSkill = ours
		in.staleSkill = ours && string(b) != c.skill()
		in.skillOK = !ours || !in.staleSkill
	}
	if st, err := c.readAllowState(); err == nil {
		in.version = st.Version
	}
	return in
}

// Installed reports whether this version's integration is in place: the
// MCP server registered for the user, both hooks, the /cravv skill (this
// version's, or one the user wrote), and this IntegrationVersion recorded.
// setup skips Claude Code then.
func (c *Claude) Installed() bool {
	in := c.inspect()
	return in.mcp && in.hooks && in.skillOK && in.version >= IntegrationVersion
}

// Outdated reports whether an older integration is in place (from an
// earlier version: an older version recorded, or none, or an older /cravv
// skill of ours). setup updates it without asking. A piece the user
// removed from a current install is not outdated: setup asks.
func (c *Claude) Outdated() bool {
	in := c.inspect()
	if in.mcp && in.hooks && in.skillOK && in.version >= IntegrationVersion {
		return false
	}
	return (in.mcp || in.hooks || in.ourSkill) && (in.version < IntegrationVersion || in.staleSkill)
}

// claudeUserConfig is where the claude CLI keeps user-scope MCP servers.
func (c *Claude) claudeUserConfig() string {
	if c.ConfigDir != "" {
		return filepath.Join(c.ConfigDir, ".claude.json")
	}
	return filepath.Join(c.Home, ".claude.json")
}

// mcpRegistered reports whether ~/.claude.json lists our MCP server for
// the user (what `claude mcp add --scope user` writes). Reading the file
// avoids `claude mcp get`, which starts the server to check it.
func (c *Claude) mcpRegistered() bool {
	_, ok := c.registeredServer()
	return ok
}

// registeredCommand is the program that entry starts ("" without one).
func (c *Claude) registeredCommand() string {
	raw, _ := c.registeredServer()
	var srv struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(raw, &srv)
	return srv.Command
}

func (c *Claude) registeredServer() (json.RawMessage, bool) {
	b, err := os.ReadFile(c.claudeUserConfig())
	if err != nil {
		return nil, false
	}
	var cfg struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(b, &cfg) != nil {
		return nil, false
	}
	raw, ok := cfg.MCPServers[ServerName]
	return raw, ok
}

// hooksPresent reports whether settings.json runs our hook on every event
// we use.
func (c *Claude) hooksPresent() bool {
	b, err := os.ReadFile(c.settingsPath())
	if err != nil {
		return false
	}
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
				Args    any    `json:"args"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if json.Unmarshal(b, &s) != nil {
		return false
	}
	for _, ev := range claudeHookEvents {
		found := false
		for _, g := range s.Hooks[ev] {
			for _, h := range g.Hooks {
				found = found || c.isOurHook(h.Command, h.Args)
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// editSettings loads settings.json (or {}), applies fn, and writes it back.
// Invalid JSON is an error and the file is left untouched.
func (c *Claude) editSettings(fn func(map[string]any)) error {
	path := c.settingsPath()
	settings := map[string]any{}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(strings.TrimSpace(string(b))) > 0 {
			if err := json.Unmarshal(b, &settings); err != nil {
				return fmt.Errorf("%s is not valid JSON, not changing it: %w", path, err)
			}
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	fn(settings)
	out, err := indentJSON(settings)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, out, 0o600)
}

// indentJSON writes v without HTML escaping: hook commands like `a && b`
// must stay readable. Keys come out sorted (encoding/json sorts map keys).
func indentJSON(v any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// isOurHook reports whether a hook runs `<...>/cravv-connect hook`: as a
// shell command, or on Windows also as a program with the args ["hook"].
func (c *Claude) isOurHook(cmd string, args any) bool {
	if c.windows() && args != nil {
		list, ok := args.([]any)
		return ok && len(list) == 1 && list[0] == "hook" && c.isOurProgram(cmd)
	}
	rest, ok := strings.CutSuffix(strings.TrimSpace(cmd), " hook")
	if !ok {
		return false
	}
	if c.windows() {
		prog, ok := singleProgram(rest)
		return ok && c.isOurProgram(prog)
	}
	rest = strings.Trim(rest, `'"`)
	return c.isOurProgram(rest)
}

// singleProgram returns the program of a command line that is nothing but
// one program: one quoted string, or one word without shell operators. Any
// more than that is a command the user wrote around cravv-connect.
func singleProgram(s string) (string, bool) {
	if s != "" && (s[0] == '"' || s[0] == '\'') {
		inner, ok := strings.CutSuffix(s[1:], s[:1])
		return inner, ok && !strings.Contains(inner, s[:1])
	}
	return s, !strings.ContainsAny(s, " \t\r\n;&|<>(){}$`'\"")
}

// isOurProgram reports whether a program path names cravv-connect. Windows
// file names ignore case and end in .exe.
func (c *Claude) isOurProgram(prog string) bool {
	if !c.windows() {
		return filepath.Base(prog) == ServerName
	}
	base := strings.ToLower(path.Base(strings.ReplaceAll(prog, `\`, "/")))
	return strings.TrimSuffix(base, ".exe") == ServerName
}

// hookEntry is the hook that runs bin. On Windows it has args, so Claude
// Code starts the program itself: a command line would run in Git Bash or
// PowerShell, whichever is installed.
func (c *Claude) hookEntry(bin string) map[string]any {
	h := map[string]any{"type": "command", "command": shellarg.POSIX(bin) + " hook", "timeout": claudeHookTimeout}
	if c.windows() {
		h["command"], h["args"] = bin, []any{"hook"}
	}
	return h
}

// setHooks replaces any cravv-connect hook entries with fresh ones.
func (c *Claude) setHooks(settings map[string]any, bin string) {
	c.removeHooks(settings)
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, ev := range claudeHookEvents {
		groups, _ := hooks[ev].([]any)
		hooks[ev] = append(groups, map[string]any{
			"hooks": []any{c.hookEntry(bin)},
		})
	}
	settings["hooks"] = hooks
}

// removeHooks drops our hook commands, then any groups and events that
// became empty because of it. Everything else is left as it was.
func (c *Claude) removeHooks(settings map[string]any) {
	hooks, ok := settings["hooks"].(map[string]any)
	if !ok {
		return
	}
	for ev, v := range hooks {
		groups, ok := v.([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(groups))
		for _, g := range groups {
			group, ok := g.(map[string]any)
			if !ok {
				kept = append(kept, g)
				continue
			}
			list, ok := group["hooks"].([]any)
			if !ok {
				kept = append(kept, g)
				continue
			}
			var rest []any
			for _, h := range list {
				if hm, ok := h.(map[string]any); ok {
					if cmd, _ := hm["command"].(string); c.isOurHook(cmd, hm["args"]) {
						continue
					}
				}
				rest = append(rest, h)
			}
			if len(rest) == 0 && len(list) > 0 {
				continue
			}
			group["hooks"] = rest
			kept = append(kept, group)
		}
		if len(kept) == 0 {
			delete(hooks, ev)
		} else {
			hooks[ev] = kept
		}
	}
	if len(hooks) == 0 {
		delete(settings, "hooks")
	}
}
