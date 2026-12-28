package agent

import (
	"fmt"
	"regexp"
	"strings"
)

const illustrationScheme = "illust://"

// IllustrationPlaceholder 返回第 slot 张配图在正文里的占位地址。
func IllustrationPlaceholder(slot int) string {
	return fmt.Sprintf("%s%d", illustrationScheme, slot)
}

var (
	sceneImagePattern    = regexp.MustCompile(`!\[[^\]]*\]\(\s*([^)\s]*)[^)]*\)`)
	sceneBlankRunPattern = regexp.MustCompile(`\n{3,}`)
)

// NOTE: 只保留本幕分配的占位，补回漏写的配图。
func normalizeIllustrationRefs(text string, allocated []string) string {
	if !strings.Contains(text, "![") && len(allocated) == 0 {
		return text
	}
	valid := make(map[string]bool, len(allocated))
	for _, u := range allocated {
		valid[u] = true
	}
	seen := map[string]bool{}
	text = sceneImagePattern.ReplaceAllStringFunc(text, func(m string) string {
		url := sceneImagePattern.FindStringSubmatch(m)[1]
		if !valid[url] || seen[url] {
			return ""
		}
		seen[url] = true
		return "\n\n" + m + "\n\n"
	})
	for _, u := range allocated {
		if !seen[u] {
			seen[u] = true
			text += "\n\n![配图](" + u + ")"
		}
	}
	return strings.TrimSpace(sceneBlankRunPattern.ReplaceAllString(text, "\n\n"))
}
