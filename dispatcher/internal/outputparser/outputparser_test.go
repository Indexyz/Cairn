package outputparser

import "testing"

func TestExtractJSONObjectEdgeCases(t *testing.T) {
	cases := []struct {
		name  string
		input string
		key   string
		want  string
	}{
		{"plain", `{"a":"b"}`, "a", "b"},
		{"fenced", "here:\n```json\n{\"a\":\"b\"}\n```", "a", "b"},
		{"noise_before", "fn() { if (x) { return {y: 1}; } } {\"ok\":\"yes\"} trailing", "ok", "yes"},
		{"braces_in_string", "prefix {\"msg\":\"} { \\\"nested\\\" }\",\"k\":\"v\"} suffix", "k", "v"},
		{"invalid_outer_valid_inner", "{ \"broken\": , {\"inner\":\"found\"} }", "inner", "found"},
		{"empty_object", "text {} more", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obj, err := ExtractJSONObject(tc.input)
			if err != nil {
				t.Fatalf("ExtractJSONObject failed: %v", err)
			}
			if tc.key != "" && obj[tc.key] != tc.want {
				t.Fatalf("obj[%q] = %v, want %q", tc.key, obj[tc.key], tc.want)
			}
		})
	}
	if _, err := ExtractJSONObject("no json here { invalid }"); err == nil {
		t.Fatal("expected error for invalid input")
	}
}
