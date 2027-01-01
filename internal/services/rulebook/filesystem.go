package rulebook

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

const (
	RulebookPath    = "COC_kp.md"
	SpellbookPath   = "COC_spell.md"
	MonsterbookPath = "COC_monster.md"
)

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
	sources := []struct {
		virtualPath string
		hostPath    string
	}{
		{RulebookPath, paths.Rulebook},
		{SpellbookPath, paths.Spellbook},
		{MonsterbookPath, paths.Monsterbook},
	}
	var loadErrors []error
	for _, source := range sources {
		hostPath := source.hostPath
		if hostPath == "" {
			hostPath = source.virtualPath
		}
		file, err := loadBookFile(hostPath)
		if err != nil {
			loadErrors = append(loadErrors, fmt.Errorf("%s from %q: %w", source.virtualPath, hostPath, err))
			continue
		}
		books.files[source.virtualPath] = file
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
