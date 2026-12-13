package ai

import (
	"archive/zip"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const maxExtractedChars = 50000

var plainTextExts = map[string]struct{}{
	"txt": {}, "csv": {}, "json": {}, "md": {}, "markdown": {}, "py": {}, "js": {}, "ts": {},
	"jsx": {}, "tsx": {}, "html": {}, "css": {}, "xml": {}, "yaml": {}, "yml": {}, "toml": {},
	"ini": {}, "cfg": {}, "log": {}, "sql": {}, "sh": {}, "bat": {}, "c": {}, "cpp": {},
	"h": {}, "hpp": {}, "java": {}, "go": {}, "rs": {}, "rb": {}, "php": {}, "swift": {},
	"kt": {}, "scala": {}, "r": {}, "lua": {}, "pl": {}, "dart": {}, "vue": {}, "svelte": {},
}

type ExtractedFile struct {
	Name      string `json:"name,omitempty"`
	Type      string `json:"type,omitempty"`
	Ext       string `json:"ext,omitempty"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	CharCount int    `json:"charCount,omitempty"`
	Sheets    int    `json:"sheets,omitempty"`
	Error     string `json:"error,omitempty"`
}

type ImageBase64Result struct {
	DataURL string `json:"dataURL,omitempty"`
	Error   string `json:"error,omitempty"`
}

func ExtractFileText(filePath string) ExtractedFile {
	name := filepath.Base(filePath)
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filePath)), ".")

	if _, ok := plainTextExts[ext]; ok {
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return ExtractedFile{Error: err.Error()}
		}
		return buildExtracted(name, "text", ext, string(raw), 0)
	}

	switch ext {
	case "docx":
		text, err := extractDocxText(filePath)
		if err != nil {
			return ExtractedFile{Error: err.Error()}
		}
		return buildExtracted(name, "docx", ext, text, 0)

	case "xlsx":
		text, sheets, err := extractXlsxText(filePath)
		if err != nil {
			return ExtractedFile{Error: err.Error()}
		}
		return buildExtracted(name, "excel", ext, text, sheets)

	default:
		return ExtractedFile{Error: fmt.Sprintf("Unsupported file type: .%s", ext)}
	}
}

func ReadImageBase64(filePath string) ImageBase64Result {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filePath)), ".")
	mimeType := "image/png"
	switch ext {
	case "jpg", "jpeg":
		mimeType = "image/jpeg"
	case "gif":
		mimeType = "image/gif"
	case "webp":
		mimeType = "image/webp"
	case "svg":
		mimeType = "image/svg+xml"
	}

	raw, err := os.ReadFile(filePath)
	if err != nil {
		return ImageBase64Result{Error: err.Error()}
	}
	return ImageBase64Result{
		DataURL: fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(raw)),
	}
}

func buildExtracted(name, kind, ext, text string, sheets int) ExtractedFile {
	runes := []rune(text)
	total := len(runes)
	truncated := total > maxExtractedChars
	if truncated {
		text = string(runes[:maxExtractedChars])
	}
	return ExtractedFile{
		Name:      name,
		Type:      kind,
		Ext:       ext,
		Text:      text,
		Truncated: truncated,
		CharCount: total,
		Sheets:    sheets,
	}
}

func extractDocxText(filePath string) (string, error) {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return "", err
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()

		dec := xml.NewDecoder(rc)
		var out strings.Builder
		for {
			tok, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", err
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local == "p" && out.Len() > 0 {
					out.WriteByte('\n')
				} else if t.Name.Local == "tab" {
					out.WriteByte('\t')
				} else if t.Name.Local == "br" {
					out.WriteByte('\n')
				}
			case xml.CharData:
				out.Write(t)
			}
		}
		return out.String(), nil
	}
	return "", fmt.Errorf("word/document.xml not found in docx")
}

func extractXlsxText(filePath string) (string, int, error) {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return "", 0, err
	}
	defer zr.Close()

	sharedStrings := readXlsxSharedStrings(zr)
	var out strings.Builder
	sheetCount := 0

	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "xl/worksheets/sheet") || !strings.HasSuffix(f.Name, ".xml") {
			continue
		}
		sheetCount++
		rc, err := f.Open()
		if err != nil {
			continue
		}
		out.WriteString(fmt.Sprintf("--- Sheet: %s ---\n", strings.TrimSuffix(filepath.Base(f.Name), ".xml")))
		writeXlsxSheetCSV(rc, sharedStrings, &out)
		out.WriteString("\n\n")
		_ = rc.Close()
	}

	return out.String(), sheetCount, nil
}

func readXlsxSharedStrings(zr *zip.ReadCloser) []string {
	for _, f := range zr.File {
		if f.Name != "xl/sharedStrings.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil
		}
		defer rc.Close()

		var sst struct {
			Items []struct {
				T string `xml:"t"`
				R []struct {
					T string `xml:"t"`
				} `xml:"r"`
			} `xml:"si"`
		}
		if xml.NewDecoder(rc).Decode(&sst) != nil {
			return nil
		}
		res := make([]string, 0, len(sst.Items))
		for _, item := range sst.Items {
			if item.T != "" {
				res = append(res, item.T)
			} else {
				var sb strings.Builder
				for _, r := range item.R {
					sb.WriteString(r.T)
				}
				res = append(res, sb.String())
			}
		}
		return res
	}
	return nil
}

func writeXlsxSheetCSV(rc io.Reader, shared []string, out *strings.Builder) {
	var sheet struct {
		Rows []struct {
			Cells []struct {
				Type string `xml:"t,attr"`
				V    string `xml:"v"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	if xml.NewDecoder(rc).Decode(&sheet) != nil {
		return
	}
	for _, row := range sheet.Rows {
		vals := make([]string, 0, len(row.Cells))
		for _, cell := range row.Cells {
			val := cell.V
			if cell.Type == "s" {
				if idx, err := strconv.Atoi(val); err == nil && idx >= 0 && idx < len(shared) {
					val = shared[idx]
				}
			}
			vals = append(vals, val)
		}
		out.WriteString(strings.Join(vals, ","))
		out.WriteByte('\n')
	}
}
