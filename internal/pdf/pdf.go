package pdf

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/signintech/gopdf"
)

type Chapter struct {
	Title string
	Lines []string
}

type Document struct {
	Title      string
	Disclaimer string
	Locale     string
	ChartLines []string
	Chapters   []Chapter
}

func Render(doc Document) ([]byte, error) {
	pdf := gopdf.GoPdf{}
	pdf.Start(gopdf.Config{PageSize: *gopdf.PageSizeA4})
	if err := pdf.AddTTFFontData("noto", fontTTF); err != nil {
		return nil, fmt.Errorf("embed font: %w", err)
	}
	pdf.AddPage()
	if err := pdf.SetFont("noto", "", 16); err != nil {
		return nil, err
	}
	if err := writeWrapped(&pdf, doc.Title, 16, 28); err != nil {
		return nil, err
	}
	_ = pdf.SetFont("noto", "", 10)
	disclaimer := doc.Disclaimer
	if disclaimer == "" {
		disclaimer = "這是傳統文化敘事，不是科學預測。星敘不判斷疾病、壽命、生育、投資收益或注定的感情。"
	}
	if err := writeWrapped(&pdf, disclaimer, 10, 16); err != nil {
		return nil, err
	}
	_ = pdf.SetFont("noto", "", 12)
	if err := writeWrapped(&pdf, "盤面摘要（星曜只來自分盤引擎）", 12, 20); err != nil {
		return nil, err
	}
	_ = pdf.SetFont("noto", "", 10)
	for _, line := range doc.ChartLines {
		if err := writeWrapped(&pdf, line, 10, 15); err != nil {
			return nil, err
		}
	}
	for _, ch := range doc.Chapters {
		if err := pdf.SetFont("noto", "", 13); err != nil {
			return nil, err
		}
		if err := writeWrapped(&pdf, ch.Title, 13, 22); err != nil {
			return nil, err
		}
		_ = pdf.SetFont("noto", "", 10)
		for _, line := range ch.Lines {
			if err := writeWrapped(&pdf, line, 10, 15); err != nil {
				return nil, err
			}
		}
	}
	var buf bytes.Buffer
	if _, err := pdf.WriteTo(&buf); err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte("%PDF")) {
		return nil, fmt.Errorf("pdf header missing")
	}
	return buf.Bytes(), nil
}

func writeWrapped(pdf *gopdf.GoPdf, text string, size, leading float64) error {
	for _, line := range wrap(text, 38) {
		if pdf.GetY()+leading > 800 {
			pdf.AddPage()
			if err := pdf.SetFont("noto", "", size); err != nil {
				return err
			}
		}
		if err := pdf.Cell(nil, line); err != nil {
			return err
		}
		pdf.Br(leading)
	}
	return nil
}

func wrap(s string, max int) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return []string{""}
	}
	var lines []string
	runes := []rune(s)
	for len(runes) > 0 {
		n := max
		if n > len(runes) {
			n = len(runes)
		}
		lines = append(lines, string(runes[:n]))
		runes = runes[n:]
	}
	return lines
}
