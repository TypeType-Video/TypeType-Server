package db

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"
)

// TestSigningSecretSurvivesARestart runs in a database of its own on the test server (TEST_DATABASE_URL).
func TestSigningSecretSurvivesARestart(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	fresh := freshDatabase(ctx, t, dsn)
	var got [3]string
	start := func(i int) {
		pool, err := Open(ctx, fresh)
		if err != nil {
			t.Error(err)
			return
		}
		defer pool.Close()
		if got[i], err = SigningSecret(ctx, pool); err != nil {
			t.Error(err)
		}
	}
	var together sync.WaitGroup
	for i := range 2 {
		together.Go(func() { start(i) })
	}
	together.Wait()
	start(2)
	if len(got[0]) != 64 || got[1] != got[0] || got[2] != got[0] {
		t.Fatalf("three starts gave keys of %d, %d and %d characters that differ", len(got[0]), len(got[1]), len(got[2]))
	}
}
