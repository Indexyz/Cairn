// Package outputparser finds the first JSON object in free-form model output.
package outputparser

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

var fencedBlock = regexp.MustCompile("(?is)```(?:json)?\\s*\\n?(.*?)```")

// ExtractJSONObject returns the first JSON object found, preferring the whole
// text and fenced blocks before scanning every `{` position.
func ExtractJSONObject(text string) (map[string]any, error) {
	seen := map[string]bool{}
	for _, candidate := range candidateSegments(text) {
		segment := strings.TrimSpace(candidate)
		if segment == "" || seen[segment] {
			continue
		}
		seen[segment] = true

		if object, ok := decodeObject(segment); ok {
			return object, nil
		}
		for index := 0; index < len(segment); index++ {
			if segment[index] != '{' {
				continue
			}
			end := findBalancedObjectEnd(segment, index)
			if end < 0 {
				continue
			}
			if object, ok := decodeObject(segment[index : end+1]); ok {
				return object, nil
			}
		}
	}
	return nil, errors.New("no JSON object found in output")
}

func candidateSegments(text string) []string {
	segments := []string{strings.TrimSpace(text)}
	if strings.Contains(text, "```") {
		for _, match := range fencedBlock.FindAllStringSubmatch(text, -1) {
			segments = append(segments, strings.TrimSpace(match[1]))
		}
	}
	return segments
}

func findBalancedObjectEnd(s string, start int) int {
	n := len(s)
	// Fast reject: valid JSON objects must have `}` or `"` as the first non-whitespace token after `{`.
	probe := start + 1
	for probe < n {
		c := s[probe]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			probe++
			continue
		}
		break
	}
	if probe >= n || (s[probe] != '"' && s[probe] != '}') {
		return -1
	}

	depth := 0
	inString := false
	escaped := false
	for i := start; i < n; i++ {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func decodeObject(text string) (map[string]any, bool) {
	if len(text) < 2 || text[0] != '{' || text[len(text)-1] != '}' {
		return nil, false
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(text), &value); err != nil || value == nil {
		return nil, false
	}
	return value, true
}
