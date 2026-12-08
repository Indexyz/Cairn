package outputparser

import (
	"strings"
	"testing"
)

func BenchmarkExtractJSONObjectLargeNoise(b *testing.B) {
	// Realistic large tool output containing many non-JSON braces before the final JSON payload.
	noise := strings.Repeat("function foo() { if (a) { return { bar: 1, baz: 2 }; } }\n", 1000)
	input := noise + "\n{\"kind\":\"fact\",\"description\":\"found it\"}\n"
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		obj, err := ExtractJSONObject(input)
		if err != nil || obj["kind"] != "fact" {
			b.Fatalf("unexpected result: %v %v", obj, err)
		}
	}
}
