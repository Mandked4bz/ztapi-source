package common

import "testing"

// Hypothesis only: a stateless 6146-token request, prices in nano-CNY.
// Not a tariff source. Do not infer cache usage from prompt length.
func TestS89CacheJanuaryStress(t *testing.T) {
	for _, tc := range []struct {
		source                string
		standard, read, write int64
	}{
		{"gemini-4-hydrogen", 1200, 60, 1500},
		{"gemini-helium", 1200, 60, 1500},
		{"gemini-4-neon", 2400, 120, 3000},
	} {
		t.Run(tc.source, func(t *testing.T) {
			if tc.write*4 != tc.standard*5 || tc.read*20 != tc.standard {
				t.Fatal("invalid stress scenario")
			}
			for _, sample := range []struct {
				shared   int64
				eligible int64
			}{{4095, 0}, {4096, 4096}, {6146, 4096}} {
				n := min(sample.shared, int64(6146-2050))
				if n < 4096 {
					n = 0
				}
				if n != sample.eligible {
					t.Fatal("tail or minimum changed")
				}
				ordinary := 6146 * tc.standard
				hit := (6146-n)*tc.standard + n*tc.read
				fill := (6146-n)*tc.standard + n*tc.write
				factor := tc.standard / 1200
				if n == 0 && (hit != ordinary || fill != ordinary) || n > 0 && (ordinary != 7375200*factor || hit != 2705760*factor || fill != 8604000*factor) {
					t.Fatalf("ordinary/read/write %d/%d/%d", ordinary, hit, fill)
				}
			}
			for _, unsafe := range []string{`{"cache_write_tokens":4096}`, `{"cached_tokens":4096}`, `{"cache_write_tokens":null}`, `{"cacheControl":{"ttl":"300s"}}`} {
				if !geminiCacheUnproven([]byte(unsafe)) {
					t.Fatal("unproven cache accepted")
				}
			}
		})
	}
}
