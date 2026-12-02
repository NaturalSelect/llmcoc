package handlers

// NOTE: 配图文件回收。配图按内容哈希落盘，文件和房间之间没有归属表，唯一的联系是消息里的引用，所以按引用回收。
// 跟在房间回收之后：被回收房间的消息已经删除，它独占的图在同一轮就成了孤儿；被收藏的房间永不回收，它的图也一直保留。

import (
	"strings"
	"time"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/imagestore"
	"gorm.io/gorm"
)

// NOTE: 配图落盘到写进消息 meta 之间有一小段空档，修改时间在宽限期内的文件不删，避免误删刚画好的图。
const orphanImageGrace = time.Hour

const imageScanBatchSize = 500

// referencedImageHashes 返回所有现存消息引用的配图哈希（小写）。
// NOTE: 新增在消息里引用配图文件的方式，必须加进这里，否则被引用的图会被当成孤儿删掉。
// 一种是 writer 消息 meta 里的配图结果，一种是旧消息正文里的 <image_ref>（早期会追加到任意 kind 的消息上，所以不能只扫 image）。
func referencedImageHashes() (map[string]bool, error) {
	referenced := make(map[string]bool)
	var batch []models.Message
	err := models.DB.Model(&models.Message{}).
		Select("id", "content", "meta").
		Where("(content LIKE ? OR meta LIKE ?)", "%<image_ref%", `%"illustrations"%`).
		FindInBatches(&batch, imageScanBatchSize, func(_ *gorm.DB, _ int) error {
			for _, m := range batch {
				for _, ref := range extractImageRefs(m.Content) {
					referenced[ref.Hash] = true
				}
				if m.Meta.Data == nil {
					continue
				}
				for _, ill := range m.Meta.Data.Illustrations {
					if hash := strings.ToLower(strings.TrimSpace(ill.Hash)); hash != "" {
						referenced[hash] = true
					}
				}
			}
			return nil
		}).Error
	if err != nil {
		return nil, err
	}
	return referenced, nil
}

// purgeOrphanImages 返回删除的文件数。
// NOTE: 取引用失败必须直接返回，拿空集合去删会清空整个配图目录。
func purgeOrphanImages(now time.Time) (int, error) {
	referenced, err := referencedImageHashes()
	if err != nil {
		return 0, err
	}
	report := imagestore.DefaultStore().RemoveUnreferenced(referenced, now.Add(-orphanImageGrace))
	for _, err := range report.Errors {
		purgeLog.Error("purge image file failed", "err", err)
	}
	return report.Deleted, nil
}
