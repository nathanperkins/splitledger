package statement

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func compressFlate(t *testing.T, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(payload); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	return buf.Bytes()
}

// makePseudoRandomBytes builds incompressible bytes of exact length so we can dial
// any target zlib compression ratio deterministically (noise prefix + zero tail).
func makePayloadWithNoise(totalSize, noiseBytes int) []byte {
	out := make([]byte, totalSize)
	var x uint64 = 0x9e3779b97f4a7c15
	for i := range noiseBytes {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		out[i] = byte(x)
	}
	return out
}

func buildPDFWithFlateStreams(streams [][]byte, isImage bool) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	subtype := ""
	if isImage {
		subtype = "/Subtype /Image "
	}
	for i, s := range streams {
		fmt.Fprintf(&b, "%d 0 obj\n<< %s/Filter /FlateDecode /Length %d >>\nstream\n", i+1, subtype, len(s))
		b.Write(s)
		b.WriteString("\nendstream\nendobj\n")
	}
	b.WriteString("%%EOF\n")
	return b.Bytes()
}

func TestValidatePDFSafety_AllowsRealisticLargeUtilityBillStreams(t *testing.T) {
	// 6 MiB decompressed from ~200 KiB compressed (~30:1, exceeds old 4 MiB per-stream limit).
	single := compressFlate(t, makePayloadWithNoise(6<<20, 200<<10))
	if err := ValidatePDFSafety(buildPDFWithFlateStreams([][]byte{single}, true)); err != nil {
		t.Fatalf("expected 6 MiB (~30:1) image stream to pass, got: %v", err)
	}

	// Four 6 MiB streams (24 MiB total, exceeds old 16 MiB total limit).
	if err := ValidatePDFSafety(buildPDFWithFlateStreams([][]byte{single, single, single, single}, true)); err != nil {
		t.Fatalf("expected 24 MiB multi-stream PDF to pass, got: %v", err)
	}
}

func TestValidatePDFSafety_EnforcesRatioStreamAndTotalLimits(t *testing.T) {
	// 1. Dynamic ratio band: ~100 KiB compressed -> 6 MiB (~60:1 <= 100:1) passes,
	//    while ~100 KiB compressed -> 12 MiB (~120:1 > 100:1) is rejected for ratio.
	okRatio := compressFlate(t, makePayloadWithNoise(6<<20, 100<<10))
	if err := ValidatePDFSafety(buildPDFWithFlateStreams([][]byte{okRatio}, true)); err != nil {
		t.Fatalf("expected 60:1 6 MiB stream to pass, got: %v", err)
	}
	badRatio := compressFlate(t, makePayloadWithNoise(14<<20, 100<<10))
	err := ValidatePDFSafety(buildPDFWithFlateStreams([][]byte{badRatio}, true))
	if !errors.Is(err, ErrInvalidPDF) || !strings.Contains(err.Error(), "decompression ratio") || !strings.Contains(err.Error(), ">=") {
		t.Fatalf("expected decompression ratio error, got: %v", err)
	}

	// 2. High-ratio tiny bomb (~1000:1, > 4 MiB floor).
	highRatio := compressFlate(t, bytes.Repeat([]byte("A"), 5<<20))
	err = ValidatePDFSafety(buildPDFWithFlateStreams([][]byte{highRatio}, true))
	if !errors.Is(err, ErrInvalidPDF) || !strings.Contains(err.Error(), "decompression ratio") {
		t.Fatalf("expected decompression ratio error on tiny bomb, got: %v", err)
	}

	// 3. Per-stream absolute limit (> 32 MiB even at ~75:1 ratio, below 100:1).
	oversizedSingle := compressFlate(t, makePayloadWithNoise(33<<20, 450<<10))
	err = ValidatePDFSafety(buildPDFWithFlateStreams([][]byte{oversizedSingle}, true))
	if !errors.Is(err, ErrInvalidPDF) || !strings.Contains(err.Error(), "stream > 32 MiB") {
		t.Fatalf("expected per-stream > 32 MiB error, got: %v", err)
	}

	// 4. Total decompressed limit (> 64 MiB across 11 x 6 MiB ~30:1 streams).
	sixMiB := compressFlate(t, makePayloadWithNoise(6<<20, 200<<10))
	streams := make([][]byte, 11) // 66 MiB > 64 MiB total cap
	for i := range streams {
		streams[i] = sixMiB
	}
	err = ValidatePDFSafety(buildPDFWithFlateStreams(streams, true))
	if !errors.Is(err, ErrInvalidPDF) || !strings.Contains(err.Error(), "total > 64 MiB") {
		t.Fatalf("expected total > 64 MiB error, got: %v", err)
	}
}
