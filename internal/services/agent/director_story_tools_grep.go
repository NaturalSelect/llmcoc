package agent

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/llmcoc/server/internal/models"
)

const (
	storyGrepDefaultContext = 1
	storyGrepMaxContext     = 5
	storyGrepMaxMatches     = 30
	storyGrepMaxLineRunes   = 400
	storyGrepMaxRunes       = 8000
)

type grepStoryAction struct{}

func (grepStoryAction) Execute(call ToolCall, actx ActionContext) []ToolResult {
	if strings.TrimSpace(call.Pattern) == "" || utf8.RuneCountInString(call.Pattern) > 512 {
		return storyResult(ToolGrepStory, "SYSTEM REJECT: grep_story.pattern 不能为空或超过 512 字。")
	}
	re, err := regexp.Compile(call.Pattern)
	if err != nil {
		return storyResult(ToolGrepStory, "SYSTEM REJECT: grep_story.pattern 不是合法的 Go RE2 正则表达式。")
	}
	source, reject := actx.storySource()
	if reject != "" {
		return storyResult(ToolGrepStory, reject)
	}
	search := storySearch{re: re, context: storyGrepDefaultContext, remaining: storyGrepMaxRunes - 256}
	if call.ContextLines != nil {
		search.context = min(max(*call.ContextLines, 0), storyGrepMaxContext)
	}
	head := "<story_grep"
	if source == nil {
		if call.Path != "" {
			return storyResult(ToolGrepStory, "SYSTEM REJECT: 旧模组请省略 path，直接检索故事原文。")
		}
		lines, reject := loadStoryLines(actx)
		if reject != "" {
			return storyResult(ToolGrepStory, reject)
		}
		head += fmt.Sprintf(` pattern="%s"`, xmlAttr(storyXMLText(call.Pattern)))
		search.remaining -= utf8.RuneCountInString(head)
		search.add(models.ScenarioSourceFile{}, lines)
	} else {
		for _, file := range source.Files {
			if file.LineCount == 0 || (call.Path != "" && file.Path != call.Path) {
				continue
			}
			lines, reject := sourceStoryLines(source, file.Path)
			if reject != "" {
				return storyResult(ToolGrepStory, reject)
			}
			search.add(file, lines)
		}
		if search.lines == 0 {
			return storyResult(ToolGrepStory, storyInvalidPath)
		}
	}
	head += fmt.Sprintf(` matches="%d" lines="%d"`, search.matches, search.lines)
	if search.matches == 0 {
		return storyResult(ToolGrepStory, head+"/>")
	}
	head += fmt.Sprintf(` shown="%d"`, search.shown)
	if search.shown < search.matches {
		head += ` truncated="true" note="还有未显示的命中，请限定路径、收窄正则或用 read_story 续读"`
	}
	return storyResult(ToolGrepStory, head+">\n"+search.body.String()+"</story_grep>")
}

type storySearch struct {
	re        *regexp.Regexp
	context   int
	remaining int
	matches   int
	lines     int
	shown     int
	body      strings.Builder
}

// NOTE: 所有文件共用一个预算。超过上限后继续统计命中行数，但不再为每个命中分配空间。
func (s *storySearch) add(file models.ScenarioSourceFile, lines []string) {
	s.lines += len(lines)
	type block struct{ start, end int }
	var blocks []block
	offsets := make(map[int]int)
	limit := len(lines)
	for i, line := range lines {
		if s.matches >= storyGrepMaxMatches || s.remaining == 0 {
			if s.re.MatchString(line) {
				s.matches++
				limit = min(limit, i)
			}
			continue
		}
		match := s.re.FindStringIndex(line)
		if match == nil {
			continue
		}
		s.matches++
		offsets[i] = match[0]
		start, end := max(i-s.context, 0), i+s.context+1
		if n := len(blocks); n > 0 && start <= blocks[n-1].end {
			blocks[n-1].end = end
		} else {
			blocks = append(blocks, block{start, end})
		}
	}
	for _, b := range blocks {
		open := "<block>\n"
		if file.Path != "" {
			open = fmt.Sprintf(`<block path="%s" ocr="%t">`, storyPathAttr(file.Path), file.OCR) + "\n"
		}
		const closeBlock = "</block>\n"
		// NOTE: 相邻命中合并后首块也可能很大。逐行扣除，先留好闭合标签，不输出只有前文的块。
		budget := s.remaining - utf8.RuneCountInString(open) - len(closeBlock)
		shown := 0
		var body strings.Builder
		for i := b.start; i < min(b.end, limit); i++ {
			offset, hit := offsets[i]
			row := storySearchLine(file, lines[i], i+1, offset, hit)
			budget -= utf8.RuneCountInString(row)
			if budget < 0 {
				break
			}
			body.WriteString(row)
			if hit {
				shown++
			}
		}
		if shown > 0 {
			s.body.WriteString(open + body.String() + closeBlock)
			s.shown += shown
		}
		s.remaining = max(budget, 0)
		if s.remaining == 0 {
			return
		}
	}
}

func storySearchLine(file models.ScenarioSourceFile, line string, number, offset int, hit bool) string {
	sep := "-"
	if hit {
		sep = ":"
	}
	column := 1
	text, _, complete := storyPrefix(line, storyGrepMaxLineRunes)
	if !complete {
		// NOTE: 超长行也要让主持看到命中位置；列号可直接交给 read_story。
		if file.Path != "" && offset > 0 && offset < len(line) {
			column += utf8.RuneCountInString(line[:offset])
			text, _, _ = storyPrefix(line[offset:], storyGrepMaxLineRunes)
		}
		text += fmt.Sprintf("…(本行共%d字，用read_story读全文)", utf8.RuneCountInString(line))
	}
	row := fmt.Sprintf("%d%s%s", number, sep, text)
	if file.Path == "" {
		return row + "\n"
	}
	return fmt.Sprintf(`<line column="%d"%s>%s</line>`, column, storyPageAttr(file, number), row) + "\n"
}
