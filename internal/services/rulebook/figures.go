package rulebook

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"regexp"
	"strings"
)

const (
	maxFigureBytes = 4 * 1024 * 1024
	maxFigureSide  = 4096
)

var figureLink = regexp.MustCompile(`^!\[([^\]]*)\]\(([a-z-]+)/([a-zA-Z0-9._-]+\.(?:jpe?g|png))\)$`)

type Figure struct {
	Caption   string
	MediaType string
	Data      []byte
}

func (books FS) ReadFigure(path string, line int) (Figure, error) {
	text, _, err := books.ReadLines(path, line, line)
	if err != nil {
		return Figure{}, err
	}
	var directory string
	switch path {
	case RulebookPath:
		directory = "keeper-art"
	case agesPath:
		directory = "ages-art"
	}
	link := figureLink.FindStringSubmatch(strings.TrimSpace(text))
	if link == nil || link[2] != directory {
		return Figure{}, errors.New("该行没有可读取的本地图版")
	}

	data, err := readBundledFigure(directory, link[3])
	if err != nil {
		return Figure{}, err
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") {
		return Figure{}, errors.New("图版不是有效的 JPEG 或 PNG")
	}
	if config.Width > maxFigureSide || config.Height > maxFigureSide {
		return Figure{}, errors.New("图版尺寸超过读取上限")
	}
	return Figure{Caption: link[1], MediaType: "image/" + format, Data: data}, nil
}

func readBundledFigure(directory, name string) ([]byte, error) {
	assetUnavailable := errors.New("本地图版不可读取")
	root, err := os.OpenRoot(sourceDir)
	if err != nil {
		return nil, assetUnavailable
	}
	defer root.Close()
	figures, err := root.OpenRoot(directory)
	if err != nil {
		return nil, assetUnavailable
	}
	defer figures.Close()

	info, err := figures.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, assetUnavailable
	}
	if info.Size() > maxFigureBytes {
		return nil, errors.New("图版文件超过读取上限")
	}
	file, err := figures.Open(name)
	if err != nil {
		return nil, assetUnavailable
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxFigureBytes+1))
	if err != nil {
		return nil, assetUnavailable
	}
	if len(data) > maxFigureBytes {
		return nil, errors.New("图版文件超过读取上限")
	}
	return data, nil
}
