package rulebook

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadFigureFromMountedLine(t *testing.T) {
	paths := writeBookFiles(t, "# 标题\n![平面图](keeper-art/plan.png)\n", "法术", "怪物")
	directory := filepath.Join(sourceDir, "keeper-art")
	if err := os.Mkdir(directory, 0755); err != nil {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(directory, "plan.png"), encoded.String())
	books, err := LoadFS(paths)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, paths.Rulebook, "# 修改后的磁盘文件")

	figure, err := books.ReadFigure(RulebookPath, 2)
	if err != nil || figure.Caption != "平面图" || figure.MediaType != "image/png" || !bytes.Equal(figure.Data, encoded.Bytes()) {
		t.Fatalf("ReadFigure returned %q, %q, %d bytes, %v", figure.Caption, figure.MediaType, len(figure.Data), err)
	}
}

func TestReadFigureRejectsUnavailableReferences(t *testing.T) {
	lines := []string{
		"# 标题",
		"![外部](https://example.com/plan.png)",
		"![越界](keeper-art/../plan.png)",
		"![其他资料](ages-art/plan.png)",
		"![缺失](keeper-art/missing.png)",
		"![无效](keeper-art/invalid.png)",
		"![太大](keeper-art/large.png)",
		"![太宽](keeper-art/wide.png)",
	}
	paths := writeBookFiles(t, strings.Join(lines, "\n"), "![非法资料](keeper-art/wide.png)", "怪物")
	directory := filepath.Join(sourceDir, "keeper-art")
	if err := os.Mkdir(directory, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(directory, "invalid.png"), "不是图片")
	writeTestFile(t, filepath.Join(directory, "large.png"), strings.Repeat("a", maxFigureBytes+1))
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewGray(image.Rect(0, 0, maxFigureSide+1, 1))); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(directory, "wide.png"), encoded.String())
	books, err := LoadFS(paths)
	if err != nil {
		t.Fatal(err)
	}
	for line := 0; line <= len(lines)+1; line++ {
		if _, err := books.ReadFigure(RulebookPath, line); err == nil {
			t.Errorf("unexpected image at line %d", line)
		}
	}
	for _, path := range []string{SpellbookPath, paths.Rulebook, "../COC_kp.md"} {
		if _, err := books.ReadFigure(path, 1); err == nil {
			t.Errorf("unexpected image from %q", path)
		}
	}
}

func TestReadFigureRejectsLinksOutsideBundledDirectory(t *testing.T) {
	paths := writeBookFiles(t, "![平面图](keeper-art/plan.png)", "法术", "怪物")
	outside := t.TempDir()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(outside, "plan.png"), encoded.String())
	directory := filepath.Join(sourceDir, "keeper-art")
	if err := os.Symlink(outside, directory); err != nil {
		t.Skipf("cannot create fixture symlink: %v", err)
	}
	books, err := LoadFS(paths)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := books.ReadFigure(RulebookPath, 1); err == nil {
		t.Fatal("followed a figure directory outside the rulebook directory")
	}
	if err := os.Remove(directory); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(directory, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "plan.png"), filepath.Join(directory, "plan.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := books.ReadFigure(RulebookPath, 1); err == nil {
		t.Fatal("followed a figure file outside its directory")
	}
}

func TestReadBundledFigures(t *testing.T) {
	t.Chdir("../../..")
	books, err := LoadFS(SourcePaths{})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{RulebookPath, agesPath} {
		hits, err := books.Grep(path, `^!\[.*\]\((keeper-art|ages-art)/`)
		if err != nil || len(hits) == 0 {
			t.Fatalf("no bundled images in %s: %v", path, err)
		}
		for _, hit := range hits {
			if _, err := books.ReadFigure(path, hit.LineNum); err != nil {
				t.Errorf("%s:%d: %v", path, hit.LineNum, err)
			}
		}
	}
}
