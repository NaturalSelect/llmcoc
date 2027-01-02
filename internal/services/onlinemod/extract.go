// NOTE: 保留文档原件、本地提取的正文和内嵌图片。所有层级共用解压预算，以实际读取量为准。
package onlinemod

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"github.com/llmcoc/server/internal/models"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

var (
	// ErrUnsupportedArchive 表示压缩包是 rar 或 7z，本包不解这两种格式。
	ErrUnsupportedArchive = errors.New("不支持 rar / 7z 压缩包")
	// ErrNoDocument 表示没有任何可抽取的文档。
	ErrNoDocument = errors.New("压缩包里没有可提取的文档")

	errArchiveLimit = errors.New("压缩包超出解压限制")
	errSourcePath   = errors.New("文档路径无效或重复")
	// errEmptyText 表示文件能解析但没有任何文字（例如只有图片的 docx）。
	errEmptyText = errors.New("文件没有文字内容")
)

// NOTE: 这三个上限是包级变量只是为了让测试能调小；生产代码不要修改。
var (
	maxZipEntries         = MaxDocuments
	maxEntryBytes   int64 = 30 << 20
	maxArchiveBytes int64 = MaxExpandedBytes
)

const (
	// NOTE: 认领编译任务时用相同的上限复核暂存文件。
	MaxDocuments     = 200
	MaxExpandedBytes = 200 << 20
	MaxTextBytes     = 2 << 20
	// maxPDFTextBytes 限制 PDF 抽取阶段读入内存的文本量，之后仍会按 MaxTextBytes 截断。
	maxPDFTextBytes = 16 << 20
	maxPDFPages     = 10000
	maxDerivedBytes = MaxExpandedBytes
	truncatedNote   = "\n\n[正文超过 2MB，已截断]"

	// 候选正文的判定阈值（skill 规则）：原文件大于 2000 字节且正文超过 3000 字。
	candidateMinFileBytes = 2000
	candidateMinRunes     = 3000

	// maxOCRPerArchive 限制一个压缩包最多送去 OCR 的 PDF 数，免得一个异常压缩包耗光服务商的每日额度。
	maxOCRPerArchive = 5
)

// Document 是抽取出的一篇文档。
type Document struct {
	// Path 对 zip 条目是（解码后的）包内路径，对单文件输入是 filename。
	Path string
	// NOTE: 图片类型由内容决定，不依赖扩展名。
	Kind string
	// Runes 是正文的 rune 数（不含截断说明）。
	Runes         int
	Text          string
	OriginalBytes []byte `json:"-"`
	// NOTE: 只有符合直传条件的 PDF 才填 PDF，不能根据有无原件推断直传。
	PDF        []byte `json:"-"`
	Truncated  bool
	ParentPath string
	Page       int
	PageLines  []int
	MediaNote  string
	// Candidate 表示它像一篇完整的模组正文：原文件字节数 > 2000 且 Runes > 3000。
	Candidate bool
	// OCR 表示正文来自 OCR 服务：PDF 本地抽取为空或乱码，且 OCR 成功。
	OCR bool
	// Garbled 表示正文疑似乱码且没能修复（没有配置 OCR、OCR 失败或超出次数上限），内容不可信。
	Garbled bool
}

// OCR 是 PDF 本地抽取不可用时的兜底识别服务，返回 Markdown 或纯文本。
type OCR interface {
	ParsePDF(ctx context.Context, name string, data []byte) (string, error)
}

var (
	magicZip = []byte("PK\x03\x04")
	magicPDF = []byte("%PDF")
	magicRar = []byte("Rar!")
	magic7z  = []byte("7z\xbc\xaf\x27\x1c")
)

// Extract 按文件内容的魔数（而不是扩展名）判断类型并抽取正文，结果按 Runes 从多到少排序。不使用 OCR。
func Extract(data []byte, filename string) ([]Document, error) {
	return ExtractDocuments(context.Background(), data, filename, ExtractOptions{})
}

type ExtractOptions struct {
	OCR              OCR
	MaxDirectPDFSize int
}

func ExtractDocuments(ctx context.Context, data []byte, filename string, options ExtractOptions) ([]Document, error) {
	ex := &extractor{ctx: ctx, ocr: options.OCR, maxDirectPDFSize: options.MaxDirectPDFSize, paths: make(map[string]bool)}
	if filename != "" {
		name, err := sourceName(filename)
		if err != nil {
			return nil, err
		}
		filename = name
	}
	switch {
	case bytes.HasPrefix(data, magicZip):
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, fmt.Errorf("打开压缩包失败: %w", err)
		}
		if findEntry(zr, docxMainPart) != nil {
			return ex.single(data, "docx", filename)
		}
		return ex.zipDocs(zr)
	case bytes.HasPrefix(data, magicPDF):
		return ex.single(data, "pdf", filename)
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return ex.single(data, "png", filename)
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return ex.single(data, "jpeg", filename)
	case bytes.HasPrefix(data, magicRar), bytes.HasPrefix(data, magic7z):
		return nil, ErrUnsupportedArchive
	}
	kind := kindByName(filename)
	if kind != "txt" && kind != "md" {
		return nil, ErrNoDocument
	}
	return ex.single(data, kind, filename)
}

// kindByName 只认文本类扩展名，用于没有可识别魔数的单文件。
func kindByName(name string) string {
	switch strings.ToLower(path.Ext(strings.ReplaceAll(name, "\\", "/"))) {
	case ".txt":
		return "txt"
	case ".md", ".markdown":
		return "md"
	}
	return ""
}

// NOTE: zip 内只读取支持的文件类型，不递归解压其他压缩包。
func kindByEntry(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".docx":
		return "docx"
	case ".pdf":
		return "pdf"
	case ".png":
		return "png"
	case ".jpg", ".jpeg":
		return "jpeg"
	}
	return kindByName(name)
}

type extractor struct {
	ctx              context.Context
	ocr              OCR
	maxDirectPDFSize int
	entries          int
	total            int64
	derived          int64
	paths            map[string]bool
	// ocrCalls 是已经送去 OCR 的次数（含失败）。
	ocrCalls int
}

func (ex *extractor) single(data []byte, kind, filename string) ([]Document, error) {
	name := filename
	if name == "" {
		name = "document." + kind
	}
	ex.entries = 1
	docs, err := ex.document(data, kind, name)
	if errors.Is(err, errEmptyText) {
		return nil, fmt.Errorf("%w: %s", ErrNoDocument, name)
	}
	if err != nil {
		return nil, fmt.Errorf("提取 %s 失败: %w", name, err)
	}
	return docs, nil
}

func (ex *extractor) zipDocs(zr *zip.Reader) ([]Document, error) {
	if err := ex.countEntries(len(zr.File)); err != nil {
		return nil, err
	}
	var docs []Document
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name, err := sourceName(entryName(f))
		if err != nil {
			return nil, err
		}
		if skipEntry(name) {
			continue
		}
		kind := kindByEntry(name)
		if kind == "" {
			continue
		}
		body, err := ex.readFile(f)
		if errors.Is(err, errArchiveLimit) {
			return nil, fmt.Errorf("%w（条目 %s）", err, name)
		}
		if err != nil {
			log.Warn("skip zip entry: read failed", "entry", name, "err", err)
			continue
		}
		group, err := ex.document(body, kind, name)
		if errors.Is(err, errArchiveLimit) || errors.Is(err, errSourcePath) {
			return nil, fmt.Errorf("%w（条目 %s）", err, name)
		}
		if err != nil {
			log.Warn("skip zip entry: extract failed", "entry", name, "kind", kind, "err", err)
			continue
		}
		docs = append(docs, group...)
	}
	if len(docs) == 0 {
		return nil, ErrNoDocument
	}
	sortDocs(docs)
	return docs, nil
}

func sortDocs(docs []Document) {
	sort.SliceStable(docs, func(i, j int) bool { return docs[i].Runes > docs[j].Runes })
}

func (ex *extractor) countEntries(n int) error {
	ex.entries += n
	if ex.entries > maxZipEntries {
		return fmt.Errorf("%w: 含嵌入资源共 %d 个条目，上限 %d", errArchiveLimit, ex.entries, maxZipEntries)
	}
	return nil
}

// NOTE: 解压失败前已经读到的字节也计入总量。
func (ex *extractor) readFile(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return ex.readExpanded(rc, maxEntryBytes)
}

func (ex *extractor) readExpanded(r io.Reader, limit int64) ([]byte, error) {
	allowed := min(maxEntryBytes, maxArchiveBytes-ex.total, limit)
	data, err := io.ReadAll(io.LimitReader(r, allowed+1))
	ex.total += int64(len(data))
	switch {
	case int64(len(data)) > maxEntryBytes:
		return nil, fmt.Errorf("%w: 单个文件解压后超过 %d 字节", errArchiveLimit, maxEntryBytes)
	case ex.total > maxArchiveBytes:
		return nil, fmt.Errorf("%w: 解压总量超过 %d 字节", errArchiveLimit, maxArchiveBytes)
	}
	return data, err
}

// entryName 返回解码后的包内路径。
// NOTE: 国内工具常用 GBK 写文件名且不置 UTF-8 标志。名字本身已是合法 UTF-8 时保持原样，
// 因为 Info-ZIP 等工具会写没有标志的 UTF-8 名字，对它再按 GB18030 解码会变成乱码；
// GBK 字节恰好构成合法 UTF-8 的概率极低。
func entryName(f *zip.File) string {
	name := f.Name
	if !utf8.ValidString(name) {
		dec, err := simplifiedchinese.GB18030.NewDecoder().String(name)
		if err != nil || strings.ContainsRune(dec, utf8.RuneError) {
			return ""
		}
		name = dec
	}
	return strings.ReplaceAll(name, "\\", "/")
}

func sourceName(raw string) (string, error) {
	name, err := models.NormalizeSourcePath(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errSourcePath, err)
	}
	return name, nil
}

// skipEntry 跳过目录、__MACOSX、点开头的文件和 Office 的 ~$ 锁文件。
func skipEntry(name string) bool {
	if name == "" || strings.HasSuffix(name, "/") {
		return true
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "__MACOSX" || strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "~$") {
			return true
		}
	}
	return false
}

func findEntry(zr *zip.Reader, name string) *zip.File {
	for _, f := range zr.File {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func (ex *extractor) document(raw []byte, kind, name string) ([]Document, error) {
	doc := Document{Path: name, Kind: kind, OriginalBytes: raw}
	var children []Document
	var err error
	switch kind {
	case "docx":
		children, err = ex.docx(&doc)
	case "pdf":
		if len(raw) <= ex.maxDirectPDFSize && bytes.HasPrefix(raw, magicPDF) {
			doc.PDF = raw
		}
		err = doc.readPDFText()
		if err != nil && doc.PDF == nil {
			return nil, err
		}
		// NOTE: 直传模式仅在本地提取，不把原件发送给 OCR。OCR 给的是整篇文本，没有可靠页码。
		if err == nil && doc.PDF == nil && needsOCR(doc.Text) {
			if better, ok := ex.ocrText(raw, name); ok {
				doc.Text, doc.OCR, doc.PageLines, doc.Truncated = better, true, nil, false
			}
		}
		children, err = ex.pdfImages(&doc)
	case "txt", "md":
		doc.Text = decodeText(raw)
	case "png", "jpeg":
		doc.Kind, err = models.CheckSourceImage(raw)
	default:
		return nil, fmt.Errorf("未知类型 %q", kind)
	}
	if err != nil {
		return nil, err
	}
	if doc.Kind != "png" && doc.Kind != "jpeg" {
		doc.finalizeText()
		if strings.TrimSpace(doc.Text) == "" {
			if kind == "txt" || kind == "md" {
				return nil, errEmptyText
			}
			doc.Text, doc.Runes, doc.PageLines = "", 0, nil
			doc.MediaNote += "未提取到可读文字，不能作为主文档。"
		}
	}
	docs := append([]Document{doc}, children...)
	for _, d := range docs {
		if ex.paths[d.Path] {
			return nil, fmt.Errorf("%w: %s", errSourcePath, d.Path)
		}
		ex.paths[d.Path] = true
		ex.derived += int64(len(d.Text))
		if d.ParentPath != "" {
			ex.derived += int64(len(d.OriginalBytes))
		}
		if ex.derived > maxDerivedBytes {
			return nil, fmt.Errorf("%w: 提取的正文和图片总量超限", errArchiveLimit)
		}
	}
	return docs, nil
}

// ocrText 把本地抽不出可用文字的 PDF 交给 OCR；返回的文字仍不可用时视为失败。
func (ex *extractor) ocrText(raw []byte, name string) (string, bool) {
	if ex.ocr == nil || ex.ocrCalls >= maxOCRPerArchive || ex.ctx.Err() != nil {
		return "", false
	}
	ex.ocrCalls++
	text, err := ex.ocr.ParsePDF(ex.ctx, path.Base(name), raw)
	if err != nil {
		log.Warn("pdf ocr failed, keep local text", "entry", name, "err", err)
		return "", false
	}
	if needsOCR(text) {
		log.Warn("pdf ocr returned unusable text, keep local text", "entry", name)
		return "", false
	}
	return text, true
}

// NOTE: 先清理非法编码再替换部首，字数不含额外的截断提示。
func (d *Document) finalizeText() {
	text := strings.ToValidUTF8(d.Text, "")
	text = strings.ReplaceAll(text, "\x00", "")
	tooLong := len(text) > MaxTextBytes
	if tooLong {
		cut := MaxTextBytes
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut]
		d.Truncated = true
	}
	d.Text = normalizeRadicals(text)
	d.Runes = utf8.RuneCountInString(text)
	d.Garbled = looksGarbled(d.Text)
	d.Candidate = !d.Garbled && !d.Truncated && len(d.OriginalBytes) > candidateMinFileBytes && d.Runes > candidateMinRunes
	if d.Truncated {
		d.PageLines = nil
		if tooLong {
			d.Text += truncatedNote
		}
	}
}

// decodeText 解码 txt / md：去 UTF-8 BOM，认 UTF-16 BOM，其余非法 UTF-8 按 GB18030 处理，并统一换行符。
func decodeText(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte{0xff, 0xfe}), bytes.HasPrefix(b, []byte{0xfe, 0xff}):
		if dec, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder().Bytes(b); err == nil {
			b = dec
		}
	case !utf8.Valid(b):
		if dec, err := simplifiedchinese.GB18030.NewDecoder().Bytes(b); err == nil {
			b = dec
		}
	}
	text := strings.TrimPrefix(string(b), "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

const docxMainPart = "word/document.xml"

var (
	// NOTE: <w:tab/> 只认无属性的写法：<w:tabs> 里带属性的 <w:tab w:pos=…/> 是制表位定义，不是制表符。
	// <w:br> 的属性（如 w:type="page"）无关紧要，一律当换行。
	reDocxMark = regexp.MustCompile(`</w:p>|</w:tc>|</w:tr>|<w:br\b[^>]*>|<w:tab\s*/>`)
	reXMLTag   = regexp.MustCompile(`<[^>]+>`)
	reSpaceNL  = regexp.MustCompile(`[ \t]+\n`)
	reManyNL   = regexp.MustCompile(`\n{3,}`)
)

// NOTE: DOCX 正文只取 word/document.xml，图片只读本包，不解析指向外部的关系。
func (ex *extractor) docx(doc *Document) ([]Document, error) {
	data := doc.OriginalBytes
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("不是有效的 docx: %w", err)
	}
	if err := ex.countEntries(len(zr.File)); err != nil {
		return nil, err
	}
	f := findEntry(zr, docxMainPart)
	if f == nil {
		return nil, fmt.Errorf("docx 缺少 %s", docxMainPart)
	}
	xml, err := ex.readFile(f)
	if err != nil {
		return nil, err
	}
	s := reDocxMark.ReplaceAllStringFunc(string(xml), func(m string) string {
		switch {
		case m == "</w:tc>":
			return " | "
		case strings.HasPrefix(m, "<w:tab"):
			return "\t"
		}
		return "\n"
	})
	s = reXMLTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = reSpaceNL.ReplaceAllString(s, "\n")
	s = reManyNL.ReplaceAllString(s, "\n\n")
	doc.Text = strings.TrimSpace(s)
	return ex.docxImages(doc, zr)
}

// NOTE: 不用 Reader.GetPlainText：它按字体资源名（F9、C2_0 这类）跨页缓存解码表，只认第一次见到的那份。
// 很多 PDF 每页的子集字体都叫同一个名字但字形映射不同，整本提取时后面的页会用错解码表，全变成 U+FFFD。
// NOTE: 逐页独立提取并在页间补换行，按还原后的正文记行号，不能按原始流的行数推断。
func (d *Document) readPDFText() (err error) {
	data := d.OriginalBytes
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("PDF 解析失败: %v", r)
		}
	}()
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if isUnsupportedEncryption(err) {
		dec, derr := decryptPDF(data)
		if derr != nil {
			return fmt.Errorf("PDF 解析失败: %w（用空密码解密也失败: %v）", err, derr)
		}
		r, err = pdf.NewReader(bytes.NewReader(dec), int64(len(dec)))
	}
	if err != nil {
		return fmt.Errorf("PDF 解析失败: %w", err)
	}
	var sb strings.Builder
	var firstErr error
	line := 1
	var starts []int
	for i, count := 1, r.NumPage(); i <= count; i++ {
		if i > maxPDFPages || sb.Len() >= maxPDFTextBytes {
			d.Truncated = true
			break
		}
		if i > 1 {
			sb.WriteByte('\n')
			line++
		}
		starts = append(starts, line)
		page, perr := pdfPageText(r, i)
		if perr != nil {
			if firstErr == nil {
				firstErr = perr
			}
			log.Warn("skip pdf page: extract failed", "page", i, "err", perr)
			continue
		}
		if len(page) > maxPDFTextBytes-sb.Len() {
			page = page[:maxPDFTextBytes-sb.Len()]
			d.Truncated = true
		}
		page = strings.Trim(joinVerticalLines(page), "\r\n")
		sb.WriteString(page)
		line += strings.Count(page, "\n")
	}
	if firstErr != nil {
		if strings.TrimSpace(sb.String()) == "" {
			return fmt.Errorf("PDF 解析失败: %w", firstErr)
		}
		d.Truncated = true
		d.MediaNote = "部分页面文字提取失败。"
	}
	d.Text, d.PageLines = sb.String(), starts
	return nil
}

func pdfPageText(r *pdf.Reader, i int) (text string, err error) {
	defer func() {
		if p := recover(); p != nil {
			text, err = "", fmt.Errorf("%v", p)
		}
	}()
	page := r.Page(i)
	if pageNeedsToUnicode(page) {
		return toUnicodePageText(page)
	}
	return page.GetPlainText(nil)
}

// reSentenceEnd 在句末标点后补换行；后一个字符是标点或收引号时不拆，免得把「。」」拆开。
var reSentenceEnd = regexp.MustCompile(`([。！？])([^\n。！？”’」』）)"'])`)

// joinVerticalLines 处理逐字换行的 PDF：超过 60% 的非空行只有 1–2 个字时，
// 去掉行内换行，空行当段落分隔，再在句末标点后断行。普通 PDF 原样返回。
func joinVerticalLines(text string) string {
	lines := strings.Split(text, "\n")
	nonEmpty, short := 0, 0
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		nonEmpty++
		if utf8.RuneCountInString(t) <= 2 {
			short++
		}
	}
	if nonEmpty == 0 || short*10 <= nonEmpty*6 {
		return text
	}
	var sb strings.Builder
	paragraph := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" {
			paragraph = sb.Len() > 0
			continue
		}
		if paragraph {
			sb.WriteString("\n\n")
			paragraph = false
		}
		sb.WriteString(t)
	}
	return reSentenceEnd.ReplaceAllString(sb.String(), "$1\n$2")
}
