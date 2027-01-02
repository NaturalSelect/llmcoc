// NOTE: 嵌入资源始终属于其父文档，不访问外部链接，也不把资源名解释成主机路径。
package onlinemod

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/referenceimage"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

func (ex *extractor) docxImages(doc *Document, zr *zip.Reader) ([]Document, error) {
	var images []Document
	var skipped int
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name, err := sourceName(entryName(f))
		if err != nil {
			return nil, err
		}
		rel, media := strings.CutPrefix(name, "word/media/")
		if !media || skipEntry(name) {
			continue
		}
		data, err := ex.readFile(f)
		if errors.Is(err, errArchiveLimit) {
			return nil, err
		}
		if err != nil {
			skipped++
			continue
		}
		kind, err := models.CheckSourceImage(data)
		if err != nil {
			skipped++
			continue
		}
		name, err = sourceName(doc.Path + ".media/" + rel)
		if err != nil {
			skipped++
			continue
		}
		images = append(images, Document{Path: name, Kind: kind, OriginalBytes: data, ParentPath: doc.Path})
	}
	if skipped > 0 {
		doc.MediaNote += fmt.Sprintf("有 %d 个嵌入资源无法读取、格式不支持或超限，已跳过。", skipped)
	}
	return images, nil
}

// NOTE: pdfcpu 按页码、对象号排序回调。以这两个数字命名，避免复用资源名造成重名或顺序漂移。
func (ex *extractor) pdfImages(doc *Document) ([]Document, error) {
	doc.MediaNote += "仅提取可读的 PNG/JPEG 位图，不含矢量图或页面排版。"
	ctx, cancel := context.WithTimeout(ex.ctx, time.Minute)
	defer cancel()
	conf := model.NewStatelessConfiguration()
	conf.Limits.MaxImagePixels = referenceimage.MaxSide * referenceimage.MaxSide
	conf.Limits.MaxImageBytes = conf.Limits.MaxImagePixels * 4
	conf.Limits.MaxDecodeBytes = conf.Limits.MaxImageBytes
	conf.Limits.MaxStreamBytes = maxEntryBytes
	var images []Document
	var skipped int
	digest := func(img model.Image, _ bool, _ int) error {
		if err := ex.countEntries(1); err != nil {
			return err
		}
		if img.Thumb || img.IsImgMask || img.Reader == nil {
			skipped++
			return nil
		}
		data, err := ex.readExpanded(img.Reader, referenceimage.MaxBytes)
		if err != nil {
			return err
		}
		kind, err := models.CheckSourceImage(data)
		if err != nil {
			skipped++
			return nil
		}
		name, err := sourceName(fmt.Sprintf("%s.media/page-%04d-obj-%d.%s", doc.Path, img.PageNr, img.ObjNr, kind))
		if err != nil {
			skipped++
			return nil
		}
		images = append(images, Document{Path: name, Kind: kind, OriginalBytes: data, ParentPath: doc.Path, Page: img.PageNr})
		return nil
	}
	// NOTE: 第三方解析库异常不能连已成功提取的正文也丢掉。
	err := func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("提取 PDF 位图失败：%v", p)
			}
		}()
		return api.ExtractImages(ctx, bytes.NewReader(doc.OriginalBytes), nil, digest, conf)
	}()
	if errors.Is(err, errArchiveLimit) {
		return nil, err
	}
	if err != nil {
		log.Warn("PDF 图片提取不完整", "path", doc.Path, "err", err)
		doc.MediaNote += "图片提取未全部成功，请查阅原件。"
	}
	if skipped > 0 {
		doc.MediaNote += fmt.Sprintf("有 %d 个图片资源不支持或超限，已跳过。", skipped)
	}
	return images, nil
}
