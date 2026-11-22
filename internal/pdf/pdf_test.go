package pdf

import (
	"bytes"
	"strings"
	"testing"
)

func TestCJKSample(t *testing.T) {
	for _, sample := range []string{
		"繁體：星敘的紫微命盤，讀得懂、問得下去。這不是科學預測。",
		"简体：星叙的紫微命盘，读得懂、问得下去。这不是科学预测。",
	} {
		bin, err := Render(Document{
			Title:      "星敘 Ziwei AI",
			Disclaimer: sample,
			ChartLines: []string{"命宮 紫微(廟)", "官祿 天機"},
			Chapters: []Chapter{{
				Title: "① 自我敘事",
				Lines: []string{sample, "傳統文化敘事，不判斷疾病、壽命、生育、投資或注定感情。"},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(bin, []byte("%PDF")) || len(bin) < 2000 {
			t.Fatalf("pdf too small: %d", len(bin))
		}
		if !bytes.Contains(bin, []byte("Noto")) && !bytes.Contains(bin, []byte("noto")) && !strings.Contains(string(bin), "NotoSans") {
			// gopdf may subset the name. A non-trivial file with the embedded font is the automated gate.
			if len(bin) < 10000 {
				t.Fatalf("expected embedded font payload, size %d", len(bin))
			}
		}
	}
}
