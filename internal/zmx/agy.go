package zmx

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The launcher accepts arbitrary shell programs. Only instrument a direct agy
// invocation with known interactive flags and literal arguments. In particular,
// never append options to a pipeline, wrapper, --settings, or print command.
const agySwitch = `(?:-c|--continue|--dangerously-skip-permissions|--new-project|--remote-agent|--remote-control|--sandbox)`
const agyValueFlag = `(?:-r|-i|--(?:add-dir|agent|conversation|effort|log-file|mode|model|project|prompt-interactive|resume))`
const shellLiteral = `(?:[a-zA-Z0-9_./:+-]+|'(?:[^'\x00-\x1f]|'\\'')*')`

var interactiveAgy = regexp.MustCompile(`^agy(?:[ \t]+(?:` + agySwitch + `|` + agyValueFlag + `(?:[ \t]+|=)` + shellLiteral + `))*$`)

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func agyLaunchCommand(command, exe string, env map[string]string) string {
	plain := strings.Trim(command, " \t")
	if !interactiveAgy.MatchString(plain) {
		return command
	}
	getenv := func(key string) string {
		if value, ok := env[key]; ok {
			return value
		}
		return os.Getenv(key)
	}
	home := getenv("HOME")
	// Do not guess which renderer a nonstandard agy data root would load,
	// and never look for commands in the project or a relative home.
	if !filepath.IsAbs(home) || getenv("ANTIGRAVITY_APP_DATA_DIR") != "" || getenv("ANTIGRAVITY_GEMINI_DIR") != "" || getenv("ANTIGRAVITY_CONFIG_REL_DIR") != "" {
		return command
	}
	line := map[string]json.RawMessage{}
	var settings struct {
		StatusLine json.RawMessage `json:"statusLine"`
	}
	data, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"))
	if err == nil {
		if json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &settings) != nil {
			return command // leave agy's settings error handling intact
		}
		switch string(settings.StatusLine) {
		case "", "true", "false", "null": // no custom command
		default:
			if json.Unmarshal(settings.StatusLine, &line) != nil {
				return command
			}
		}
	} else if !os.IsNotExist(err) {
		return command
	}
	var renderer, typ string
	enabled := true
	for k, dest := range map[string]any{"command": &renderer, "type": &typ, "enabled": &enabled} {
		if v, ok := line[k]; ok && json.Unmarshal(v, dest) != nil {
			return command
		}
	}
	if typ != "" && typ != "command" || strings.IndexByte(renderer, 0) >= 0 {
		return command
	}
	callback := "exec " + shellQuote(exe) + " agy-statusline"
	if enabled && strings.TrimSpace(renderer) != "" {
		callback += " render " + shellQuote(renderer)
	} else {
		// Enabled or not, a line without a running renderer shows agy's own
		// hints. Ask agy to keep rendering those; ATC prints nothing.
		line["enabled"] = json.RawMessage(`true`)
		line["stack_with_default"] = json.RawMessage(`true`)
	}
	line["type"] = json.RawMessage(`"command"`)
	line["command"], _ = json.Marshal(callback)
	override, _ := json.Marshal(map[string]any{"statusLine": line})
	return plain + " --settings " + shellQuote(string(override))
}
