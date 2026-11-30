package ocr

import (
	"regexp"
	"strconv"
	"strings"
)

// countPDFPages extracts the page count of a PDF. The /Count entry in the
// page tree (written by fpdf and by tesseract) is authoritative when present;
// otherwise count /Page objects, rejecting the /Pages root.
func countPDFPages(pdf []byte) int {
	txt := string(pdf)
	if m := countRe.FindStringSubmatch(txt); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n
		}
	}
	matches := pageTypeRe.FindAllString(txt, -1)
	count := 0
	for _, s := range matches {
		if !strings.HasSuffix(strings.TrimSpace(s), "s") {
			count++
		}
	}
	return count
}

// expectedPageCount is the authoritative page count for the input: the number
// of fallback page images when provided, otherwise the count parsed from the
// assembled image PDF. Returns 0 when neither works.
func expectedPageCount(input PDFInput) int {
	if len(input.Pages) > 0 {
		return len(input.Pages)
	}
	return countPDFPages(input.PDF)
}

var (
	countRe    = regexp.MustCompile(`/Count\s+(\d+)`)
	pageTypeRe = regexp.MustCompile(`/Type\s*/Pages?`)
)
