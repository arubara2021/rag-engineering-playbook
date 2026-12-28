package cache

import (
	"testing"
	"time"

	"ragplatform/internal/contracts"
)

func TestCacheHitMissExpiryAndEviction(t *testing.T) {
	c := New(20*time.Millisecond, 2)
	answer := contracts.VerifiedGenerationResponse{Answer: "99.95"}
	c.Set("a", answer)
	if got, ok := c.Get("a"); !ok || got.Answer != "99.95" {
		t.Fatalf("expected cache hit, got ok=%v answer=%q", ok, got.Answer)
	}
	hits, misses, size := c.Stats()
	if hits != 1 || misses != 0 || size != 1 {
		t.Fatalf("unexpected stats: hits=%d misses=%d size=%d", hits, misses, size)
	}
	time.Sleep(30 * time.Millisecond)
	if _, ok := c.Get("a"); ok {
		t.Fatal("expected expired entry to miss")
	}

	c = New(time.Minute, 2)
	c.Set("a", answer)
	c.Set("b", answer)
	c.Set("c", answer)
	_, _, size = c.Stats()
	if size != 2 {
		t.Fatalf("expected max 2 entries, got %d", size)
	}
	if _, ok := c.Get("c"); !ok {
		t.Fatal("newest entry should be retained")
	}
	if _, ok := c.Get("a"); ok {
		t.Fatal("oldest entry should have been evicted")
	}
}
