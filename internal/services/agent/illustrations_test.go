package agent

import "testing"

func TestNormalizeIllustrationRefs(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		allocated []string
		want      string
	}{
		{"no images", "他推开门。", nil, "他推开门。"},
		{"inline image becomes its own paragraph", "前文![图](illust://1)后文", []string{"illust://1"}, "前文\n\n![图](illust://1)\n\n后文"},
		{"fabricated url removed", "a\n\n![x](https://evil.example/x.png)\n\nb", nil, "a\n\nb"},
		{"unallocated slot removed", "a\n\n![x](illust://9)\n\nb", []string{"illust://1"}, "a\n\nb\n\n![配图](illust://1)"},
		{"duplicate removed", "![a](illust://1)\n\n文\n\n![b](illust://1)", []string{"illust://1"}, "![a](illust://1)\n\n文"},
		{"missing appended in order", "正文", []string{"illust://1", "illust://2"}, "正文\n\n![配图](illust://1)\n\n![配图](illust://2)"},
		{"title is kept", `![x](illust://1 "t")`, []string{"illust://1"}, `![x](illust://1 "t")`},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeIllustrationRefs(tt.text, tt.allocated); got != tt.want {
				t.Errorf("normalizeIllustrationRefs(%q, %v) = %q, want %q", tt.text, tt.allocated, got, tt.want)
			}
		})
	}
}
