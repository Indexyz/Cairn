package domain

import (
	"testing"
	"time"
)

func BenchmarkCronNextRare(b *testing.B) {
	cron, err := ParseCron("0 0 29 2 *")
	if err != nil {
		b.Fatal(err)
	}
	start := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := cron.Next(start, time.UTC); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCronNextNever(b *testing.B) {
	cron, err := ParseCron("0 0 31 2 *")
	if err != nil {
		b.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = cron.Next(start, time.UTC)
	}
}
