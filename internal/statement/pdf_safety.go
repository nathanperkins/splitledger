package statement

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

const (
	// Receipt uploads pass through ValidatePDFSafety without buffering decompressed
	// payloads in memory (io.Discard). Allow larger legitimate raster graphics/fonts
	// found in multi-page utility and bank PDFs while still stopping compression bombs.
	maxPDFValidateStreamBytes = 32 << 20 // 32 MiB per stream
	maxPDFValidateTotalBytes  = 64 << 20 // 64 MiB total across all streams
	maxPDFDecompressionRatio  = 100      // enforced once a stream exceeds maxPDFDecompressedStreamBytes
)

// IsPDFBytes reports whether data contains the %PDF- magic header within the first 1024 bytes.
func IsPDFBytes(data []byte) bool {
	if len(data) < 5 {
		return false
	}
	head := data
	if len(head) > pdfHeaderScanLimit {
		head = head[:pdfHeaderScanLimit]
	}
	return bytes.Contains(head, []byte("%PDF-"))
}

// ValidatePDFSafety verifies data has a %PDF- header, an %%EOF trailer, and does not trigger stream
// decompression bomb limits. Used by PDF receipt scans (statement imports validate during ParsePDF).
func ValidatePDFSafety(data []byte) error {
	if !IsPDFBytes(data) {
		return ErrInvalidPDF
	}
	tail := data
	if len(tail) > 2048 {
		tail = tail[len(tail)-2048:]
	}
	if !bytes.Contains(tail, []byte("%%EOF")) {
		return fmt.Errorf("%w: missing %%EOF trailer", ErrInvalidPDF)
	}
	if err := validatePDFStreamSafety(data); err != nil {
		return err
	}
	return nil
}

func decodePDFNameEscapes(raw []byte) []byte {
	if !bytes.ContainsRune(raw, '#') {
		return raw
	}
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '#' && i+2 < len(raw) {
			if decoded, err := hex.DecodeString(string(raw[i+1 : i+3])); err == nil && len(decoded) == 1 {
				out = append(out, decoded[0])
				i += 2
				continue
			}
		}
		out = append(out, raw[i])
	}
	return out
}

func extractEnclosingPDFDict(before []byte) []byte {
	const maxLookback = 4096
	if len(before) > maxLookback {
		before = before[len(before)-maxLookback:]
	}
	// Walk backwards from endstream/stream marker matching nested << >> delimiters.
	end := bytes.LastIndex(before, []byte(">>"))
	if end < 0 {
		return before
	}
	depth := 1
	i := end - 2
	for i >= 0 {
		if i > 0 && before[i] == '>' && before[i-1] == '>' {
			depth++
			i -= 2
			continue
		}
		if i > 0 && before[i] == '<' && before[i-1] == '<' {
			depth--
			if depth == 0 {
				return before[i-1 : end+2]
			}
			i -= 2
			continue
		}
		i--
	}
	return before[:end+2]
}

func dictHasFlateFilter(dict []byte) bool {
	decoded := decodePDFNameEscapes(dict)
	for _, token := range [][]byte{
		[]byte("/FlateDecode"),
		[]byte("/Fl "),
		[]byte("/Fl\t"),
		[]byte("/Fl\r"),
		[]byte("/Fl\n"),
		[]byte("/Fl/"),
		[]byte("/Fl]"),
		[]byte("/Fl>"),
		[]byte("/Fl<"),
	} {
		if bytes.Contains(decoded, token) {
			return true
		}
	}
	return false
}

func validatePDFStreamSafety(data []byte) error {
	var totalDecompressed int64
	streams := 0
	pos := 0
	for {
		rel := bytes.Index(data[pos:], []byte("stream"))
		if rel < 0 {
			break
		}
		sStart := pos + rel
		// Require delimiter before "stream" so words like "endstream" or "upstream" are ignored.
		if sStart > 0 && isPDFNameOrWordByte(data[sStart-1]) {
			pos = sStart + 6
			continue
		}
		payloadStart := sStart + 6
		if payloadStart < len(data) && data[payloadStart] == '\r' {
			payloadStart++
		}
		if payloadStart < len(data) && data[payloadStart] == '\n' {
			payloadStart++
		}
		endRel := bytes.Index(data[payloadStart:], []byte("endstream"))
		if endRel < 0 {
			break
		}
		rawStream := bytes.TrimRight(data[payloadStart:payloadStart+endRel], "\r\n")
		pos = payloadStart + endRel + len("endstream")

		streams++
		if streams > maxPDFStreams {
			return fmt.Errorf("%w: PDF exceeded safe stream count limit (%d)", ErrInvalidPDF, maxPDFStreams)
		}

		dict := extractEnclosingPDFDict(data[:sStart])
		if !dictHasFlateFilter(dict) {
			continue
		}
		zr, err := zlib.NewReader(bytes.NewReader(rawStream))
		if err != nil {
			continue
		}
		remaining := int64(maxPDFValidateTotalBytes) - totalDecompressed
		if remaining <= 0 {
			_ = zr.Close()
			return fmt.Errorf("%w: PDF stream exceeded safe decompression limits (total > %d MiB)", ErrInvalidPDF, maxPDFValidateTotalBytes>>20)
		}
		// Reject high-ratio bombs quickly while allowing realistic raster images/fonts > 4 MiB.
		ratioLimit := max(int64(maxPDFDecompressedStreamBytes), int64(len(rawStream))*maxPDFDecompressionRatio)
		limit := int64(maxPDFValidateStreamBytes)
		capKind := "stream"
		if ratioLimit < limit {
			limit = ratioLimit
			capKind = "ratio"
		}
		if remaining < limit {
			limit = remaining
			capKind = "total"
		}
		n, copyErr := io.Copy(io.Discard, io.LimitReader(zr, limit+1))
		_ = zr.Close()
		if n > limit {
			switch capKind {
			case "ratio":
				return fmt.Errorf("%w: PDF stream exceeded safe decompression ratio (>=%d bytes from %d bytes)", ErrInvalidPDF, n, len(rawStream))
			case "total":
				return fmt.Errorf("%w: PDF stream exceeded safe decompression limits (total > %d MiB)", ErrInvalidPDF, maxPDFValidateTotalBytes>>20)
			default:
				return fmt.Errorf("%w: PDF stream exceeded safe decompression limits (stream > %d MiB)", ErrInvalidPDF, maxPDFValidateStreamBytes>>20)
			}
		}
		if copyErr != nil && !errors.Is(copyErr, io.EOF) && !errors.Is(copyErr, io.ErrUnexpectedEOF) {
			continue
		}
		totalDecompressed += n
	}
	return nil
}

func isPDFNameOrWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
