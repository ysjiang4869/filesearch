package query

import (
	"testing"
)

func TestParseAndMatchChineseAndBoolean(t *testing.T) {
	expr, err := Parse(`发票 2025 -作废`, false, false)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if !expr.Match("2025年电子发票汇总.pdf") {
		t.Fatal("expected match for Chinese 2-char + year")
	}
	if expr.Match("2025年作废发票.pdf") {
		t.Fatal("expected negated term to exclude match")
	}
	if expr.Match("2024年电子发票.pdf") {
		t.Fatal("expected AND term 2025 to be required")
	}

	// Single Chinese character recall test.
	single, err := Parse("税", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !single.Match("个人所得税完税证明.pdf") {
		t.Fatal("expected single Chinese character to match")
	}

	// OR + quoted phrase test.
	orExpr, err := Parse(`"示例咖啡 臻选店" | 体检报告`, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !orExpr.Match("消费记录：示例咖啡 臻选店 2025") {
		t.Fatal("expected quoted phrase to match")
	}
	if !orExpr.Match("2025年度体检报告.pdf") {
		t.Fatal("expected OR right clause to match")
	}
	if orExpr.Match("示例咖啡普通店") {
		t.Fatal("expected quoted phrase not to match partial")
	}
}

func TestRegexAndSnippets(t *testing.T) {
	expr, err := Parse(`^IMG_202[45]`, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !expr.Match("img_2025_001.heic") {
		t.Fatal("expected case-insensitive regex match")
	}

	docExpr, err := Parse("合同 金额", false, false)
	if err != nil {
		t.Fatal(err)
	}
	text := "第一页封面内容\f第二页：本房屋租赁合同总金额为 50000 元整。"
	snips := docExpr.ExtractSnippets(text, "content", 2)
	if len(snips) == 0 {
		t.Fatal("expected page snippet")
	}
	if snips[0].Location != "第 2 页" {
		t.Fatalf("expected 第 2 页, got %s", snips[0].Location)
	}
	if len(snips[0].Highlights) == 0 {
		t.Fatal("expected non-empty highlights")
	}
}
