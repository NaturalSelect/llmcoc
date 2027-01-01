package rulebook

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	RulebookPath    = "COC_kp.md"
	SpellbookPath   = "COC_spell.md"
	MonsterbookPath = "COC_monster.md"
	sourceDir       = "rulebooks"
)

type Source struct {
	Path        string
	Filename    string
	Description string
}

// NOTE: 每次返回独立的目录副本；只有这里登记的虚拟路径才能被挂载。
func Catalog() []Source {
	return []Source{
		{RulebookPath, "COC7th Keeper Rulebook 2002c.md", "守秘人规则书：基础规则、典籍、系统机制"},
		{SpellbookPath, "The Grand Grimoire of Cthulhu Mythos Magic 1.1 (1).md", "法术大全：法术词条、施法细节、MP/SAN 消耗"},
		{MonsterbookPath, "COC_monster.md", "怪物图鉴：怪物、神格、生物属性"},
		{"Cthulhu Through the Ages 1.0 (1).md", "Cthulhu Through the Ages 1.0 (1).md", "跨时代补充：不同年代的背景和规则"},
		{"Call of Cthulhu Keeper Deck - Curious Characters Cards.md", "Call of Cthulhu Keeper Deck - Curious Characters Cards.md", "守秘人卡牌：奇异人物"},
		{"Call of Cthulhu Keeper Deck - Phobia Cards.md", "Call of Cthulhu Keeper Deck - Phobia Cards.md", "守秘人卡牌：恐惧症"},
		{"Call of Cthulhu Keeper Deck - Unfortunate Events Cards.md", "Call of Cthulhu Keeper Deck - Unfortunate Events Cards.md", "守秘人卡牌：不幸事件"},
		{"Call of Cthulhu Keeper Deck - Weapon Cards.md", "Call of Cthulhu Keeper Deck - Weapon Cards.md", "守秘人卡牌：武器"},
		{"Additional Rules.md", "Additional Rules.md", "额外规则补充"},
		{"Additional Wiki Data.md", "Additional Wiki Data.md", "Wiki 补充资料，不是守秘人规则书正文"},
	}
}

// NOTE: 启动时一次性发布快照；缺失的资料不会阻止其余资料被读取。
var DefaultFS FS

type FS struct {
	files map[string]bookFile
}

type SourcePaths struct {
	Rulebook    string
	Spellbook   string
	Monsterbook string
}

type FileInfo struct {
	Path      string
	LineCount int
}

type bookFile struct {
	lines []string
	hash  string
}

func LoadFS(paths SourcePaths) (FS, error) {
	books := FS{files: make(map[string]bookFile)}
	overrides := map[string]string{
		RulebookPath:    paths.Rulebook,
		SpellbookPath:   paths.Spellbook,
		MonsterbookPath: paths.Monsterbook,
	}
	var loadErrors []error
	for _, source := range Catalog() {
		hostPath := overrides[source.Path]
		if hostPath == "" {
			hostPath = filepath.Join(sourceDir, source.Filename)
		}
		file, err := loadBookFile(hostPath)
		if err != nil {
			loadErrors = append(loadErrors, fmt.Errorf("%s from %q: %w", source.Path, hostPath, err))
			continue
		}
		books.files[source.Path] = file
	}
	return books, errors.Join(loadErrors...)
}

func loadBookFile(path string) (bookFile, error) {
	file, err := os.Open(path)
	if err != nil {
		return bookFile{}, err
	}
	defer file.Close()

	// NOTE: 哈希必须与行内容来自同一次读取，避免文件替换后缓存与原文不一致。
	digest := sha256.New()
	scanner := bufio.NewScanner(io.TeeReader(file, digest))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return bookFile{}, err
	}
	return bookFile{lines: lines, hash: hex.EncodeToString(digest.Sum(nil))}, nil
}

func (books FS) ListFiles() []FileInfo {
	files := make([]FileInfo, 0, len(books.files))
	for path, file := range books.files {
		files = append(files, FileInfo{Path: path, LineCount: len(file.lines)})
	}
	slices.SortFunc(files, func(a, b FileInfo) int { return strings.Compare(a.Path, b.Path) })
	return files
}

func (books FS) Hash(path string) string {
	return books.files[path].hash
}

func (books FS) lookup(path string) (bookFile, error) {
	file, ok := books.files[path]
	if !ok {
		return bookFile{}, errors.New("path 不是已加载的虚拟文件")
	}
	return file, nil
}

type GrepResult struct {
	LineNum int
	Text    string
}

func GrepRuleBook(keyword string) []GrepResult {
	hits, _ := DefaultFS.Grep(RulebookPath, keyword)
	return hits
}

func (books FS) Grep(path, keyword string) ([]GrepResult, error) {
	file, err := books.lookup(path)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(keyword) == "" {
		return nil, nil
	}
	re, err := regexp.Compile(keyword)
	if err != nil {
		re = nil
	}
	var hits []GrepResult
	for i, line := range file.lines {
		if strings.Contains(line, keyword) || (re != nil && re.MatchString(line)) {
			hits = append(hits, GrepResult{LineNum: i + 1, Text: line})
		}
	}
	return hits, nil
}

func (books FS) ReadLines(path string, start, end int) (text string, lastLine int, err error) {
	file, err := books.lookup(path)
	if err != nil {
		return "", 0, err
	}
	if start < 1 || end < start {
		return "", 0, errors.New("start 和 end 必须是正整数，且 end 不得小于 start")
	}
	if start > len(file.lines) {
		return "", 0, fmt.Errorf("start 超出文件末尾，文件共有 %d 行", len(file.lines))
	}
	lastLine = min(end, len(file.lines))
	var textBuilder strings.Builder
	for _, line := range file.lines[start-1 : lastLine] {
		textBuilder.WriteString(line)
		textBuilder.WriteByte('\n')
	}
	return textBuilder.String(), lastLine, nil
}
