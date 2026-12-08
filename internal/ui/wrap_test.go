package ui

import (
	"strings"
	"testing"
)

func TestWrapTextWordWrapAndHyphenatedForcedBreak(t *testing.T) {
	got := WrapText("hello world project", 14)
	want := "hello world\nproject"
	if got != want {
		t.Fatalf("word wrap = %q, want %q", got, want)
	}

	forced := WrapText("superlongprojectname", 10)
	wantForced := "superlong-\nprojectna-\nme"
	if forced != wantForced {
		t.Fatalf("forced break = %q, want %q", forced, wantForced)
	}

	mixed := WrapText("see projectnamehere now", 10)
	wantMixed := "see\nprojectna-\nmehere now"
	if mixed != wantMixed {
		t.Fatalf("mixed wrap = %q, want %q", mixed, wantMixed)
	}
}

func TestWrapTextPreservesVietnameseClustersAndWideRunes(t *testing.T) {
	nfd := "a\u0301b\u0300c\u0303d\u0309e\u0323f"
	got := WrapText(nfd, 4)
	lines := strings.Split(got, "\n")
	if len(lines) != 2 || lines[0] != "a\u0301b\u0300c\u0303-" || lines[1] != "d\u0309e\u0323f" {
		t.Fatalf("NFD cluster wrap = %q", got)
	}

	wide := WrapText("日本語テスト", 6)
	for _, line := range strings.Split(wide, "\n") {
		if VisibleWidth(line) > 6 {
			t.Fatalf("wide line exceeded width 6: %q (%d)", line, VisibleWidth(line))
		}
	}
}
