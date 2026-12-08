// Package prompting loads embedded prompt templates and renders placeholders.
package prompting

import (
	"bytes"
	"embed"
	"encoding/json"
	"io/fs"
	"strings"
	"sync"
)

//go:embed prompts
var promptsFS embed.FS

var promptCache sync.Map

// Load reads a prompt group resource from the embedded prompt tree.
func Load(group, name string) (string, error) {
	key := "prompts/" + group + "/" + name
	if cached, ok := promptCache.Load(key); ok {
		return cached.(string), nil
	}
	data, err := fs.ReadFile(promptsFS, key)
	if err != nil {
		return "", err
	}
	text := string(data)
	promptCache.Store(key, text)
	return text, nil
}

// GroupExists reports whether a prompt group is embedded.
func GroupExists(group string) bool {
	info, err := fs.Stat(promptsFS, "prompts/"+group)
	return err == nil && info.IsDir()
}

// Render replaces `{key}` placeholders with their values in a single pass.
func Render(template string, replacements map[string]string) string {
	if len(replacements) == 0 {
		return template
	}
	pairs := make([]string, 0, len(replacements)*2)
	for key, value := range replacements {
		pairs = append(pairs, "{"+key+"}", value)
	}
	return strings.NewReplacer(pairs...).Replace(template)
}

// FormatJSONBlock renders pretty JSON with two-space indentation and no HTML escaping.
func FormatJSONBlock(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return ""
	}
	out := buffer.String()
	if len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	return out
}

// FormatFactIDs renders the fact id list handed to the reason prompt.
func FormatFactIDs(factIDs []string) string { return FormatJSONBlock(factIDs) }

// FormatOpenIntents renders the open intent list handed to the reason prompt.
func FormatOpenIntents(intents []map[string]any) string { return FormatJSONBlock(intents) }

// FormatHints renders the hint list handed to the bootstrap prompt.
func FormatHints(hints []map[string]any) string { return FormatJSONBlock(hints) }
