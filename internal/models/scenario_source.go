package models

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/llmcoc/server/internal/referenceimage"
	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
)

// NOTE: 来源版独立持有原件，线上模组被重新提取、删除都不影响已开的游戏。
type ScenarioSource struct {
	ScenarioID      uint                       `gorm:"primaryKey;autoIncrement:false"`
	Scenario        Scenario                   `gorm:"foreignKey:ScenarioID" json:"-"`
	PrimaryPath     string                     `gorm:"not null;size:500" json:"-"`
	EndingSAN       JSONField[[]EndingSAN]     `gorm:"type:text" json:"-"`
	Reward          JSONField[*ScenarioReward] `gorm:"type:text" json:"-"`
	GeneratedAnchor string                     `gorm:"type:text" json:"-"`
	Excerpt         string                     `gorm:"type:text" json:"-"`
}

type EndingSAN struct {
	Name       string `json:"name"`
	Sign       int    `json:"sign"`
	Expression string `json:"expression"`
}

const sanPositive = `(?:[1-9][0-9]?|100)`

var endingExpression = regexp.MustCompile(`^[+-](?:0|` + sanPositive + `(?:D` + sanPositive + `(?:\+(?:0|` + sanPositive + `))?)?)$`)

func ParseEndingSAN(name, expression string) (EndingSAN, error) {
	name = strings.TrimSpace(name)
	expression = strings.ToUpper(strings.TrimSpace(expression))
	if expression == "0" {
		expression = "+0"
	}
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 || !endingExpression.MatchString(expression) {
		return EndingSAN{}, errors.New("结局 SAN 须有规则名和带正负号的整数或 NdM[+K]，各数不得超过 100")
	}
	sign := 1
	if expression[0] == '-' {
		sign = -1
	}
	return EndingSAN{Name: name, Sign: sign, Expression: expression[1:]}, nil
}

type SourceHeading struct {
	Line  int    `json:"line"`
	Title string `json:"title"`
}

type ScenarioSourceFile struct {
	ScenarioID    uint           `gorm:"primaryKey;autoIncrement:false"`
	Source        ScenarioSource `gorm:"belongsTo:Source;foreignKey:ScenarioID;references:ScenarioID" json:"-"`
	Path          string         `gorm:"primaryKey;size:500" json:"-"`
	Kind          string         `gorm:"size:16;not null"`
	OriginalBytes []byte         `gorm:"not null" json:"-"`
	Text          string         `gorm:"type:text" json:"-"`
	Origin        string         `gorm:"size:500" json:"-"`
	Page          int
	OCR           bool
	LineCount     int
	PageLines     JSONField[[]int]           `gorm:"type:text" json:"-"`
	Headings      JSONField[[]SourceHeading] `gorm:"type:text" json:"-"`
}

var encodedPathByte = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

func NormalizeSourcePath(name string) (string, error) {
	name = norm.NFC.String(strings.ReplaceAll(name, `\`, "/"))
	if !fs.ValidPath(name) || name == "." || len(name) > 1500 || utf8.RuneCountInString(name) > 500 ||
		strings.Contains(name, ":") || strings.IndexFunc(name, unicode.IsControl) >= 0 || encodedPathByte.MatchString(name) {
		return "", errors.New("模组文件须使用有效的包内相对路径")
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.TrimSpace(part) != part {
			return "", errors.New("模组文件路径不能带首尾空白")
		}
	}
	return name, nil
}

func CheckSourceImage(data []byte) (string, error) {
	return referenceimage.Check(data)
}

func (f *ScenarioSourceFile) indexText() {
	f.LineCount = strings.Count(f.Text, "\n") + 1
	var headings []SourceHeading
	line := 0
	for text := range strings.SplitSeq(f.Text, "\n") {
		line++
		text = strings.TrimSpace(text)
		if !strings.HasPrefix(text, "#") {
			continue
		}
		title := strings.TrimSpace(strings.TrimLeft(text, "#"))
		if title != "" && utf8.RuneCountInString(title) <= 100 {
			headings = append(headings, SourceHeading{Line: line, Title: title})
			if len(headings) == 32 {
				break
			}
		}
	}
	f.Headings.Data = headings
}

// NOTE: 调用方在同一事务中写入模组、私有文件和生成记录。
func StoreScenarioSource(tx *gorm.DB, header ScenarioSource, files []ScenarioSourceFile) error {
	primary, err := NormalizeSourcePath(header.PrimaryPath)
	if err != nil {
		return err
	}
	header.PrimaryPath = primary
	header.Excerpt = ""
	seen := make(map[string]bool, len(files))
	for i := range files {
		file := &files[i]
		file.ScenarioID = header.ScenarioID
		file.Path, err = NormalizeSourcePath(file.Path)
		if err != nil {
			return err
		}
		if seen[file.Path] || len(file.OriginalBytes) == 0 {
			return errors.New("模组文件重名或缺少原件")
		}
		seen[file.Path] = true
		switch file.Kind {
		case "png", "jpeg":
			format, err := CheckSourceImage(file.OriginalBytes)
			if err != nil || format != file.Kind {
				return errors.New("模组图片格式或大小不符")
			}
		case "txt", "md", "docx", "pdf":
			if !utf8.ValidString(file.Text) || strings.ContainsRune(file.Text, 0) {
				return errors.New("模组文字编码无效")
			}
			if strings.TrimSpace(file.Text) != "" {
				file.indexText()
				if file.Path == primary {
					excerpt := []rune(strings.TrimSpace(file.Text))
					header.Excerpt = string(excerpt[:min(len(excerpt), 800)])
				}
			}
		default:
			return errors.New("不支持的模组文件类型")
		}
	}
	if header.Excerpt == "" {
		return errors.New("模组缺少可读的主文档")
	}
	for _, file := range files {
		if file.Origin != "" && !seen[file.Origin] {
			return errors.New("模组图片缺少对应的原文档")
		}
	}
	if err := tx.Omit("Scenario").Create(&header).Error; err != nil {
		return err
	}
	return tx.Omit("Source").CreateInBatches(files, 8).Error
}

type StorySource struct {
	Header ScenarioSource
	Files  []ScenarioSourceFile
	db     *gorm.DB
}

func OpenScenarioSource(db *gorm.DB, scenarioID uint) (*StorySource, error) {
	source := &StorySource{db: db}
	if err := db.Where("scenario_id = ?", scenarioID).First(&source.Header).Error; err != nil {
		return nil, fmt.Errorf("读取模组来源: %w", err)
	}
	err := db.Omit("OriginalBytes", "Text").Where("scenario_id = ?", scenarioID).Order("path").Find(&source.Files).Error
	if err != nil {
		return nil, err
	}
	for _, file := range source.Files {
		if file.Path == source.Header.PrimaryPath && file.LineCount > 0 {
			return source, nil
		}
	}
	return nil, errors.New("模组主文档缺失")
}

func (s *StorySource) Text(path string) (string, error) {
	var file ScenarioSourceFile
	err := s.db.Select("text").Where("scenario_id = ? AND path = ? AND line_count > 0", s.Header.ScenarioID, path).Take(&file).Error
	return file.Text, err
}

func (s *StorySource) Image(path string) ([]byte, error) {
	var file ScenarioSourceFile
	err := s.db.Select("original_bytes").Where("scenario_id = ? AND path = ? AND kind IN ?", s.Header.ScenarioID, path, []string{"png", "jpeg"}).Take(&file).Error
	if err != nil {
		return nil, err
	}
	if _, err := CheckSourceImage(file.OriginalBytes); err != nil {
		return nil, err
	}
	return file.OriginalBytes, nil
}
