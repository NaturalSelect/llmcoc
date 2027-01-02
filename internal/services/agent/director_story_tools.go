package agent

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/llmcoc/server/internal/models"
)

const (
	storyListMaxFiles = 50
	storyListMaxRunes = 8000

	storyReadDefaultLines = 120
	storyReadMaxLines     = 300
	storyReadMaxRunes     = 8000

	storySourceUnavailable = "SYSTEM REJECT: 本模组没有可用的来源文件。"
	storyInvalidPath       = "SYSTEM REJECT: 文件路径无效或类型不符，请使用 list_story_files 中的完整路径。"
	storyTextUnavailable   = "SYSTEM REJECT: 无法读取该文档的文字。"
)

// NOTE: 只有旧模组可以读取生成日志。来源版读不到自己的文件时不能退回其他版本。
func (actx ActionContext) storySource() (*models.StorySource, string) {
	if !actx.GCtx.Session.Scenario.SourceBacked {
		return nil, ""
	}
	if actx.source == nil || actx.source.Header.ScenarioID != actx.GCtx.Session.ScenarioID {
		return nil, storySourceUnavailable
	}
	return actx.source, ""
}

func storyFile(source *models.StorySource, path string) (models.ScenarioSourceFile, bool) {
	for _, file := range source.Files {
		if file.Path == path {
			return file, true
		}
	}
	return models.ScenarioSourceFile{}, false
}

func storyResult(action ToolCallType, body string) []ToolResult {
	return []ToolResult{{Action: action, Result: body}}
}

// NOTE: 文档可能含有分页符等 XML 不能表示的字符，逐个替换才能保留原列号。
func storyXMLText(text string) string {
	return strings.Map(func(r rune) rune {
		if (r < ' ' && r != '\t' && r != '\n' && r != '\r') || r == '\ufffe' || r == '\uffff' {
			return utf8.RuneError
		}
		return r
	}, text)
}

func storyPathAttr(path string) string {
	return xmlAttr(storyXMLText(path))
}

type listStoryFilesAction struct{}

func (listStoryFilesAction) Execute(call ToolCall, actx ActionContext) []ToolResult {
	source, _ := actx.storySource()
	if source == nil {
		return storyResult(ToolListStoryFiles, storySourceUnavailable)
	}
	if call.Cursor < 0 || call.Cursor >= len(source.Files) {
		return storyResult(ToolListStoryFiles, "SYSTEM REJECT: cursor 超出清单范围。")
	}
	var body strings.Builder
	// NOTE: 按转义后的长度分页，为根标签、总数和游标留空间。
	remaining := storyListMaxRunes - 128
	next := call.Cursor
	for _, file := range source.Files[call.Cursor:] {
		row := fmt.Sprintf(`<file path="%s" kind="%s" lines="%d" primary="%t" ocr="%t"`,
			storyPathAttr(file.Path), xmlAttr(file.Kind), file.LineCount, file.Path == source.Header.PrimaryPath, file.OCR)
		if file.Origin != "" {
			row += fmt.Sprintf(` origin="%s"`, storyPathAttr(file.Origin))
		}
		if file.Page > 0 {
			row += fmt.Sprintf(` page="%d"`, file.Page)
		}
		if pages := len(file.PageLines.Data); pages > 0 {
			row += fmt.Sprintf(` pages="%d"`, pages)
		}
		row += "/>\n"
		size := utf8.RuneCountInString(row)
		if size > remaining || next-call.Cursor == storyListMaxFiles {
			break
		}
		body.WriteString(row)
		remaining -= size
		next++
	}
	if next == call.Cursor {
		return storyResult(ToolListStoryFiles, "SYSTEM REJECT: 文件信息过长，无法列出。")
	}
	head := fmt.Sprintf(`<story_files total="%d"`, len(source.Files))
	if next < len(source.Files) {
		head += fmt.Sprintf(` next_cursor="%d"`, next)
	}
	return storyResult(ToolListStoryFiles, head+">\n"+body.String()+"</story_files>")
}

// NOTE: 同一旧模组有多条生成日志时只取最新一条，包括最新一条为空的情况。
func loadStoryLines(actx ActionContext) ([]string, string) {
	scenarioID := actx.GCtx.Session.ScenarioID
	if scenarioID == 0 {
		scenarioID = actx.GCtx.Session.Scenario.ID
	}
	const noStory = "SYSTEM REJECT: 本模组没有保存故事原文，无法检索；只能依据已有剧本和 query_clues 里的资料。"
	if scenarioID == 0 {
		return nil, noStory
	}
	story, err := models.LoadScenarioStory(models.DB, scenarioID)
	if err != nil {
		return nil, "SYSTEM REJECT: 读取故事原文失败，请稍后再试。"
	}
	doc := strings.TrimRight(strings.ReplaceAll(story, "\r\n", "\n"), "\n")
	if strings.TrimSpace(doc) == "" {
		return nil, noStory
	}
	return strings.Split(doc, "\n"), ""
}

func sourceStoryLines(source *models.StorySource, path string) ([]string, string) {
	text, err := source.Text(path)
	if err != nil || text == "" {
		return nil, storyTextUnavailable
	}
	// NOTE: 与入库的换行索引对齐，保留结尾空行，避免回车干扰行尾正则匹配。
	return strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), ""
}

func storyPageAttr(file models.ScenarioSourceFile, line int) string {
	page := file.Page
	if starts := file.PageLines.Data; len(starts) > 0 {
		page = sort.Search(len(starts), func(i int) bool { return starts[i] > line })
	}
	if page > 0 {
		return fmt.Sprintf(` page="%d"`, page)
	}
	return ""
}

// NOTE: 限制的是 XML 回执的字符数，游标推进的却是原文字符数；不能切开实体或多字节字符。
func storyPrefix(line string, budget int) (text string, consumed int, complete bool) {
	for i, r := range line {
		switch r {
		case '&':
			budget -= len("&amp;")
		case '<', '>':
			budget -= len("&lt;")
		default:
			budget--
		}
		if budget < 0 {
			return xmlEscape(storyXMLText(line[:i])), consumed, false
		}
		consumed++
	}
	return xmlEscape(storyXMLText(line)), consumed, true
}

func storyFromColumn(line string, column int) (string, bool) {
	if column == 1 {
		return line, true
	}
	for offset := range line {
		column--
		if column == 0 {
			return line[offset:], true
		}
	}
	return "", false
}

type readStoryAction struct{}

func (readStoryAction) Execute(call ToolCall, actx ActionContext) []ToolResult {
	source, reject := actx.storySource()
	if reject != "" {
		return storyResult(ToolReadStory, reject)
	}
	var lines []string
	var file models.ScenarioSourceFile
	if source == nil {
		if call.Path != "" {
			return storyResult(ToolReadStory, "SYSTEM REJECT: 旧模组请省略 path，直接读取故事原文。")
		}
		lines, reject = loadStoryLines(actx)
	} else {
		if call.Path == "" {
			call.Path = source.Header.PrimaryPath
		}
		var ok bool
		file, ok = storyFile(source, call.Path)
		if !ok || file.LineCount == 0 {
			return storyResult(ToolReadStory, storyInvalidPath)
		}
		lines, reject = sourceStoryLines(source, file.Path)
	}
	if reject != "" {
		return storyResult(ToolReadStory, reject)
	}
	start := max(call.StartLine, 1)
	count := call.LineCount
	if count <= 0 {
		count = storyReadDefaultLines
	}
	if start > len(lines) {
		return storyResult(ToolReadStory, fmt.Sprintf("SYSTEM REJECT: read_story.start_line=%d 超出范围，故事原文共 %d 行。", start, len(lines)))
	}
	column := max(call.StartColumn, 1)
	first, ok := storyFromColumn(lines[start-1], column)
	if !ok || call.StartColumn < 0 {
		return storyResult(ToolReadStory, "SYSTEM REJECT: start_column 超出起始行范围。")
	}
	lines[start-1] = first
	end := min(start-1+min(count, storyReadMaxLines), len(lines))
	if source == nil {
		return storyResult(ToolReadStory, legacyStoryRead(lines, start, end))
	}
	return storyResult(ToolReadStory, sourceStoryRead(file, lines, start, end, column))
}

func sourceStoryRead(file models.ScenarioSourceFile, lines []string, start, end, column int) string {
	head := fmt.Sprintf(`<story_lines path="%s" ocr="%t" start="%d" start_column="%d" total_lines="%d"`,
		storyPathAttr(file.Path), file.OCR, start, column, len(lines))
	remaining := storyReadMaxRunes - utf8.RuneCountInString(head) - 160
	var body strings.Builder
	last, next := start-1, start
	for n := start; n <= end; n++ {
		open := fmt.Sprintf(`<line number="%d"%s>`, n, storyPageAttr(file, n))
		const closeLine = "</line>\n"
		budget := remaining - len(open) - len(closeLine)
		if budget < len("&amp;") {
			break
		}
		text, consumed, complete := storyPrefix(lines[n-1], budget)
		body.WriteString(open + text + closeLine)
		remaining = budget - utf8.RuneCountInString(text)
		last = n
		if !complete {
			column += consumed
			break
		}
		next, column = n+1, 1
	}
	head += fmt.Sprintf(` end="%d"`, last)
	if next <= len(lines) {
		head += fmt.Sprintf(` next_start_line="%d" next_start_column="%d"`, next, column)
	}
	return head + ">\n" + body.String() + "</story_lines>"
}

// NOTE: 旧版只按整行翻页，首行再长也要完整返回，不能让旧会话跳过后半行。
func legacyStoryRead(lines []string, start, end int) string {
	var body strings.Builder
	runes, last := 0, start-1
	for n := start; n <= end; n++ {
		text := fmt.Sprintf("%d|%s\n", n, xmlEscape(storyXMLText(lines[n-1])))
		size := utf8.RuneCountInString(text)
		if n > start && runes+size > storyReadMaxRunes {
			break
		}
		runes += size
		body.WriteString(text)
		last = n
	}
	head := fmt.Sprintf(`<story_lines start="%d" end="%d" total_lines="%d"`, start, last, len(lines))
	if last < len(lines) {
		head += fmt.Sprintf(` next_start_line="%d"`, last+1)
	}
	return head + ">\n" + body.String() + "</story_lines>"
}
