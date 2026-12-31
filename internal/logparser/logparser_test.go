package logparser_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/logparser"
)

func TestParseRawLogStream_CacheOutcomesANSIAndProbe(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	sampleLog := strings.Join([]string{
		"2026-12-30T03:00:01.1234567Z ##[group]Run actions/cache@v4",
		"2026-12-30T03:00:02.0000000Z \x1b[36mCache Size: ~142 MB (148897792 B)\x1b[0m",
		"2026-12-30T03:00:03.0000000Z Cache restored from key: Linux-pnpm-store-9f8e7d",
		"2026-12-30T03:00:04.0000000Z ##[group]Run docker/build-push-action@v6",
		"2026-12-30T03:00:05.0000000Z #8 importing cache manifest from gha",
		"2026-12-30T03:00:06.0000000Z ##[group]Post Run actions/cache@v4",
		"2026-12-30T03:00:07.0000000Z Cache service responded with 400 during upload: Quota exceeded",
		`2026-12-30T03:00:08.0000000Z TRIMCI_METRICS={"peak_cpu_pct":21.5,"p95_cpu_pct":14.2,"peak_ram_mb":1890,"total_ram_mb":32768}`,
	}, "\r\n")

	res, err := logparser.ParseRawLogStream(ctx, strings.NewReader(sampleLog), logparser.LogContext{
		RepoID:     10,
		WorkflowID: 20,
		JobID:      30,
		JobName:    "build",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.CacheEvents) != 2 {
		t.Fatalf("expected 2 cache events (restore_hit + save_failed_limit), got %d: %+v", len(res.CacheEvents), res.CacheEvents)
	}
	if res.CacheEvents[0].Outcome != domain.CacheRestoreHit || res.CacheEvents[0].CacheSizeMB != 142 {
		t.Fatalf("unexpected restore event: %+v", res.CacheEvents[0])
	}
	if res.CacheEvents[1].Outcome != domain.CacheSaveFailedLimit {
		t.Fatalf("expected 10GB cliff limit failure, got %+v", res.CacheEvents[1])
	}
	if !res.DockerCacheHit {
		t.Fatalf("expected DockerCacheHit=true")
	}
	if res.Probe == nil || res.Probe.P95CPUPct != 14.2 || res.Probe.TotalRAMMB != 32768 {
		t.Fatalf("expected probe metrics parsed, got %+v", res.Probe)
	}
}

func TestParseZipArchive_PreventsGitHubRootDuplicateDoubleCount(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Real GitHub Actions run log ZIPs include BOTH `1_build.txt` AND `build/2_Cache deps.txt` with identical lines!
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	fRoot, _ := zw.Create("1_build.txt")
	_, _ = fRoot.Write([]byte("2026-12-30T03:00:01.0000000Z Cache not found for input keys: Linux-npm-abc, Linux-npm-\n"))

	fStep, _ := zw.Create("build/2_Cache deps.txt")
	_, _ = fStep.Write([]byte("2026-12-30T03:00:01.0000000Z Cache not found for input keys: Linux-npm-abc, Linux-npm-\n"))
	_ = zw.Close()

	res, err := logparser.ParseZipArchive(ctx, buf.Bytes(), logparser.LogContext{RepoID: 1, WorkflowID: 2})
	if err != nil {
		t.Fatalf("unexpected zip error: %v", err)
	}
	if len(res.CacheEvents) != 1 {
		t.Fatalf("DOUBLE-COUNT BUG: expected exactly 1 cache miss event, got %d", len(res.CacheEvents))
	}
	if res.CacheEvents[0].JobName != "build" || res.CacheEvents[0].StepName != "Cache deps" {
		t.Fatalf("expected job='build', step='Cache deps', got %+v", res.CacheEvents[0])
	}
}

func TestLogParser_HostileEdgeCasesAndZipBombDefenses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Edge case 1: Nil reader
	if _, err := logparser.ParseRawLogStream(ctx, nil, logparser.LogContext{}); !apperr.IsCode(err, apperr.CodeInvalidInput) {
		t.Fatalf("expected CodeInvalidInput on nil reader, got %v", err)
	}

	// Edge case 2: Corrupt ZIP bytes
	if _, err := logparser.ParseZipArchive(ctx, []byte("not-a-valid-zip"), logparser.LogContext{}); !apperr.IsCode(err, apperr.CodeInvalidInput) {
		t.Fatalf("expected CodeInvalidInput on corrupt zip, got %v", err)
	}

	// Edge case 3: Oversized single raw stream (>10 MiB) must abort with CodeStreamLimitExceeded without OOM
	hugeStream := strings.NewReader(strings.Repeat("2026-12-30T03:00:01Z normal log line padding\n", 300_000))
	if _, err := logparser.ParseRawLogStream(ctx, hugeStream, logparser.LogContext{}); !apperr.IsCode(err, apperr.CodeStreamLimitExceeded) {
		t.Fatalf("expected CodeStreamLimitExceeded on >10MiB raw stream, got %v", err)
	}

	// Edge case 4: Malformed / out-of-range TRIMCI_METRICS JSON (e.g. peak_cpu_pct: 9999) is safely ignored
	badProbe := `2026-12-30T03:00:01Z TRIMCI_METRICS={"peak_cpu_pct":9999,"p95_cpu_pct":-5,"peak_ram_mb":100,"total_ram_mb":0}`
	res, err := logparser.ParseRawLogStream(ctx, strings.NewReader(badProbe), logparser.LogContext{})
	if err != nil || res.Probe != nil {
		t.Fatalf("expected invalid probe JSON to be safely rejected, got probe=%+v err=%v", res.Probe, err)
	}

	// Edge case 5: ZIP bomb (tiny compressed ZIP expanding past 25 MiB cumulative uncompressed limit)
	var bombBuf bytes.Buffer
	zw := zip.NewWriter(&bombBuf)
	sixMBZeros := bytes.Repeat([]byte("A"), 6*1024*1024)
	for i := 0; i < 5; i++ { // 5 * 6 MiB = 30 MiB > 25 MiB cap (compresses to ~30 KB!)
		w, _ := zw.Create("job/" + string(rune('1'+i)) + "_step.txt")
		_, _ = w.Write(sixMBZeros)
	}
	_ = zw.Close()

	if _, err := logparser.ParseZipArchive(ctx, bombBuf.Bytes(), logparser.LogContext{}); !apperr.IsCode(err, apperr.CodeStreamLimitExceeded) {
		t.Fatalf("ZIP BOMB ESCAPED: expected CodeStreamLimitExceeded, got %v", err)
	}
}

func TestSanitizedFailureSignals(t *testing.T) {
	raw := "2026-01-01T00:00:00Z --- FAIL: TestWidget/subcase (0.01s)\n2026-01-01T00:00:00Z widget_test.go:42: secret value must not be retained\n2026-01-01T00:00:00Z FAILED tests/test_api.py::test_result - sensitive data\n2026-01-01T00:00:00Z Cache restored from key: secret-key\n"
	result, err := logparser.ParseRawLogStream(context.Background(), strings.NewReader(raw), logparser.LogContext{})
	if err != nil || len(result.Signals) != 3 || result.Signals[0].Test != "TestWidget/subcase" || result.Signals[0].Line != 42 || result.Signals[1].Test != "tests/test_api.py::test_result" || !result.Signals[2].CacheHit {
		t.Fatalf("signals=%+v error=%v", result.Signals, err)
	}
}

func TestZipPropagatesBoundedStructuredSignals(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := 0; i < 25; i++ {
		f, err := z.Create(fmt.Sprintf("test/%d_step.txt", i))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(f, "--- FAIL: TestCase%d (0.01s)\n", i)
	}
	_ = z.Close()
	result, err := logparser.ParseZipArchive(context.Background(), b.Bytes(), logparser.LogContext{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Signals) != 20 {
		t.Fatalf("want 20 bounded signals, got %d", len(result.Signals))
	}
	for _, signal := range result.Signals {
		if signal.Category != "test_failure" || !strings.HasPrefix(signal.Test, "TestCase") {
			t.Fatalf("unexpected signal: %+v", signal)
		}
	}
}
