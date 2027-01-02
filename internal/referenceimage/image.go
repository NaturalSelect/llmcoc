package referenceimage

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
)

const (
	MaxBytes = 4 << 20
	MaxSide  = 4096
)

func Check(data []byte) (string, error) {
	if len(data) > MaxBytes {
		return "", errors.New("图版文件超过读取上限")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") {
		return "", errors.New("图版不是有效的 JPEG 或 PNG")
	}
	if config.Width > MaxSide || config.Height > MaxSide {
		return "", errors.New("图版尺寸超过读取上限")
	}
	return format, nil
}
