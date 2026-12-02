package handlers

import (
	"encoding/base64"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/imagestore"
)

// saveTestImage 落一张内容由 seed 决定的图片，并把修改时间改成 age 之前。
func saveTestImage(t *testing.T, seed string, age time.Duration) imagestore.Ref {
	t.Helper()
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(seed))
	ref, err := imagestore.DefaultStore().SaveDataURL(dataURL)
	if err != nil {
		t.Fatalf("save image %q: %v", seed, err)
	}
	modTime := time.Now().Add(-age)
	if err := os.Chtimes(ref.Path, modTime, modTime); err != nil {
		t.Fatalf("age image %q: %v", seed, err)
	}
	return ref
}

func imageFileExists(t *testing.T, ref imagestore.Ref) bool {
	t.Helper()
	_, err := os.Stat(ref.Path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("stat %s: %v", ref.Path, err)
	}
	return err == nil
}

// addIllustrationMessage 给房间加一条 writer 消息，meta 里引用 ref。
func addIllustrationMessage(t *testing.T, sessionID uint, ref imagestore.Ref) {
	t.Helper()
	m := models.Message{
		SessionID: sessionID,
		Role:      models.MessageRoleAssistant,
		Kind:      models.MessageKindWriter,
		Status:    models.MessageStatusDone,
		Content:   "正文 illust://1",
		Meta: models.JSONField[*models.MessageMeta]{Data: &models.MessageMeta{
			Illustrations: []models.Illustration{{Slot: 1, Status: "done", Hash: ref.Hash}},
		}},
	}
	if err := models.DB.Create(&m).Error; err != nil {
		t.Fatalf("create illustration message: %v", err)
	}
}

// addLegacyImageMessage 给房间加一条正文里带旧格式 <image_ref> 的 kp 消息。
func addLegacyImageMessage(t *testing.T, sessionID uint, ref imagestore.Ref) {
	t.Helper()
	m := models.Message{
		SessionID: sessionID,
		Role:      models.MessageRoleAssistant,
		Kind:      models.MessageKindKP,
		Status:    models.MessageStatusDone,
		Content:   fmt.Sprintf("旧叙事\n<image_ref hash=\"%s\" mime=\"%s\"/>", ref.Hash, ref.MIME),
	}
	if err := models.DB.Create(&m).Error; err != nil {
		t.Fatalf("create legacy image message: %v", err)
	}
}

func TestPurgeOnce_RemovesImagesOfPurgedSessions(t *testing.T) {
	f := newPurgeFixture(t)
	expired := f.seedPurgeSession(t, models.SessionStatusEnded, 40*24*time.Hour)
	live := f.seedPurgeSession(t, models.SessionStatusPlaying, 40*24*time.Hour)

	meta := saveTestImage(t, "expired-meta", 365*24*time.Hour)
	legacy := saveTestImage(t, "expired-legacy", 365*24*time.Hour)
	addIllustrationMessage(t, expired, meta)
	addLegacyImageMessage(t, expired, legacy)

	liveOnly := saveTestImage(t, "live-only", 365*24*time.Hour)
	addIllustrationMessage(t, live, liveOnly)

	purgeOnce(time.Now())

	if sessionExists(t, expired) {
		t.Fatal("expired session should be purged")
	}
	if imageFileExists(t, meta) || imageFileExists(t, legacy) {
		t.Error("images only referenced by the purged session should be deleted")
	}
	if !imageFileExists(t, liveOnly) {
		t.Error("image of a live session must be kept however old the file is")
	}
}

func TestPurgeOnce_KeepsImageSharedWithLiveSession(t *testing.T) {
	f := newPurgeFixture(t)
	expired := f.seedPurgeSession(t, models.SessionStatusEnded, 40*24*time.Hour)
	live := f.seedPurgeSession(t, models.SessionStatusPlaying, time.Hour)

	shared := saveTestImage(t, "shared", 365*24*time.Hour)
	addIllustrationMessage(t, expired, shared)
	addLegacyImageMessage(t, live, shared)

	purgeOnce(time.Now())

	if sessionExists(t, expired) {
		t.Fatal("expired session should be purged")
	}
	if !imageFileExists(t, shared) {
		t.Error("image still referenced by a live session must be kept")
	}
}

func TestPurgeOnce_KeepsImagesOfFavoritedSession(t *testing.T) {
	f := newPurgeFixture(t)
	id := f.seedPurgeSession(t, models.SessionStatusEnded, 40*24*time.Hour)
	f.favorite(t, id)
	ref := saveTestImage(t, "favorited", 365*24*time.Hour)
	addIllustrationMessage(t, id, ref)

	purgeOnce(time.Now())

	if !sessionExists(t, id) {
		t.Fatal("favorited session must be kept")
	}
	if !imageFileExists(t, ref) {
		t.Error("image of a favorited session must be kept")
	}
}

func TestPurgeOnce_RemovesOnlyStaleOrphanImages(t *testing.T) {
	newPurgeFixture(t)
	stale := saveTestImage(t, "stale-orphan", 2*time.Hour)
	fresh := saveTestImage(t, "fresh-orphan", time.Minute)

	purgeOnce(time.Now())

	if imageFileExists(t, stale) {
		t.Error("orphan older than the grace period should be deleted")
	}
	if !imageFileExists(t, fresh) {
		t.Error("orphan inside the grace period must be kept: its message may not be written yet")
	}
}

func TestPurgeOrphanImages_KeepsEverythingWhenReferenceScanFails(t *testing.T) {
	newPurgeFixture(t)
	ref := saveTestImage(t, "scan-fails", 365*24*time.Hour)
	if err := models.DB.Exec("DROP TABLE messages").Error; err != nil {
		t.Fatalf("drop messages: %v", err)
	}

	n, err := purgeOrphanImages(time.Now())
	if err == nil {
		t.Fatal("want an error when references cannot be read")
	}
	if n != 0 || !imageFileExists(t, ref) {
		t.Fatalf("nothing may be deleted when the scan fails, deleted=%d", n)
	}
}
