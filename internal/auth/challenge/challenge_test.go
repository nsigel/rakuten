package challenge

import (
	"context"
	randv2 "math/rand/v2"
	"strings"
	"testing"
)

func TestSolve(t *testing.T) {
	if got := PowMurmurHash128("bdJGNfEaoXX9Yqef", 4094747052); got != "6756902df6a0ac3c335b472508cef3e9" {
		t.Fatalf("PowMurmurHash128 mismatch: %s", got)
	}
	if got := PowMurmurHash128("abc", 0); got != "79d54dd1bf7137480af5e7f1b766291d" {
		t.Fatalf("PowMurmurHash128 tail mismatch: %s", got)
	}

	ch := PowChallenge{Mask: "6756", Key: "bd", Seed: 4094747052}
	cres, err := SolvePow(context.Background(), ch, randv2.New(randv2.NewPCG(1, 2)))
	if err != nil {
		t.Fatalf("SolvePow: %v", err)
	}
	if len(cres) != PowCandidateLength || !strings.HasPrefix(cres, ch.Key) {
		t.Fatalf("invalid solution %q", cres)
	}
	if hash := PowMurmurHash128(cres, ch.Seed); !strings.HasPrefix(hash, ch.Mask) {
		t.Fatalf("solution %q hash %q does not match mask %q", cres, hash, ch.Mask)
	}
}

func BenchmarkSolvePow(b *testing.B) {
	ch := PowChallenge{Mask: "6756", Key: "bd", Seed: 4094747052}
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := SolvePow(ctx, ch, randv2.New(randv2.NewPCG(1, 2))); err != nil {
			b.Fatal(err)
		}
	}
}
