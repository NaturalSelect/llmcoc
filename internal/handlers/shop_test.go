package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/models"
)

func shopRouter(userID uint) *gin.Engine {
	r := gin.New()
	auth := withAuth(userID, "tester", "user")
	r.GET("/shop/items", auth, ListShopItems)
	r.POST("/shop/purchase", auth, PurchaseItem)
	r.GET("/shop/transactions", auth, GetMyTransactions)
	return r
}

func TestListShopItems(t *testing.T) {
	initTestDB(t)
	seedShopItem(t, "卡槽扩充", 100, models.ItemTypeCardSlot, 1)
	seedShopItem(t, "金币包", 50, models.ItemTypeCoins, 100)
	uid := seedUser(t, "buyer", "user", 0, 3)

	r := shopRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/shop/items", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.ShopItem]
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Items) != 2 {
		t.Errorf("want 2 items, got %d", len(resp.Items))
	}
}

func TestListShopItems_PaginatesSecondPage(t *testing.T) {
	initTestDB(t)
	for i := 0; i < 25; i++ {
		seedShopItem(t, fmt.Sprintf("商品%d", i), i+1, models.ItemTypeCoins, 10)
	}
	uid := seedUser(t, "buyer", "user", 0, 3)

	r := shopRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/shop/items?page=2&page_size=20", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.ShopItem]
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Items) != 5 {
		t.Errorf("want 5 items, got %d", len(resp.Items))
	}
	if resp.Total != 25 || resp.TotalPages != 2 {
		t.Errorf("total=%d totalPages=%d, want 25/2", resp.Total, resp.TotalPages)
	}
}

func TestListShopItems_InactiveHidden(t *testing.T) {
	initTestDB(t)
	// Create inactive item (GORM skips false for default:true columns, so use Exec).
	inactiveID := seedShopItem(t, "Hidden", 999, models.ItemTypeCardSlot, 1)
	models.DB.Exec("UPDATE shop_items SET is_active = false WHERE id = ?", inactiveID)
	uid := seedUser(t, "buyer", "user", 0, 3)

	r := shopRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/shop/items", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.ShopItem]
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Items) != 0 {
		t.Errorf("inactive item must not appear, got %d items", len(resp.Items))
	}
}

func TestPurchaseItem_Success_CardSlot(t *testing.T) {
	initTestDB(t)
	iid := seedShopItem(t, "卡槽扩充", 100, models.ItemTypeCardSlot, 2)
	uid := seedUser(t, "buyer", "user", 200, 3)

	r := shopRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/shop/purchase", map[string]any{
		"item_id": iid,
	}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}

	var u models.User
	models.DB.First(&u, uid)
	if u.Coins != 100 {
		t.Errorf("coins = %d, want 100", u.Coins)
	}
	if u.CardSlots != 5 { // 3 + 2
		t.Errorf("card_slots = %d, want 5", u.CardSlots)
	}

	var tx models.Transaction
	if err := models.DB.Where("user_id = ?", uid).First(&tx).Error; err != nil {
		t.Errorf("transaction not recorded: %v", err)
	}
}

// TestPurchaseItem_Equipment_StacksOnRepeat 验证装备带类型和描述进入物品栏，重复购买叠加数量而不是丢弃。
func TestPurchaseItem_Equipment_StacksOnRepeat(t *testing.T) {
	initTestDB(t)
	iid := seedShopItem(t, "左轮手枪", 100, models.ItemTypeWeapon, 1)
	if err := models.DB.Model(&models.ShopItem{}).Where("id = ?", iid).Update("description", ".38 口径").Error; err != nil {
		t.Fatalf("set description: %v", err)
	}
	uid := seedUser(t, "buyer", "user", 500, 3)
	cardID := seedCard(t, uid, "Card A")

	r := shopRouter(uid)
	buy := func() {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("POST", "/shop/purchase", map[string]any{
			"item_id":           iid,
			"character_card_id": cardID,
		}))
		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
		}
	}

	buy()
	inv := cardInventory(t, cardID)
	if len(inv) != 1 || inv[0].Name != "左轮手枪" || inv[0].Desc != ".38 口径" || inv[0].Count != 1 || inv[0].Type != models.ItemTypeWeapon {
		t.Fatalf("after first purchase inventory = %+v", inv)
	}

	buy()
	inv = cardInventory(t, cardID)
	if len(inv) != 1 || inv[0].Count != 2 {
		t.Fatalf("after second purchase inventory = %+v, want one stack of 2", inv)
	}

	var u models.User
	models.DB.First(&u, uid)
	if u.Coins != 300 {
		t.Errorf("coins = %d, want 300", u.Coins)
	}
}

func TestPurchaseItem_InsufficientCoins(t *testing.T) {
	initTestDB(t)
	iid := seedShopItem(t, "卡槽扩充", 100, models.ItemTypeCardSlot, 1)
	uid := seedUser(t, "poor", "user", 50, 3) // only 50 coins

	r := shopRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/shop/purchase", map[string]any{
		"item_id": iid,
	}))

	if w.Code != http.StatusPaymentRequired {
		t.Errorf("want 402, got %d", w.Code)
	}
}

func TestPurchaseItem_NotFound(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "buyer", "user", 200, 3)

	r := shopRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/shop/purchase", map[string]any{
		"item_id": uint(9999),
	}))

	if w.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", w.Code)
	}
}

func TestPurchaseItem_InvalidBody(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "buyer", "user", 200, 3)

	r := shopRouter(uid)
	w := httptest.NewRecorder()
	// Missing item_id.
	r.ServeHTTP(w, jsonReq("POST", "/shop/purchase", map[string]any{}))

	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", w.Code)
	}
}

func TestGetMyTransactions_Empty(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "buyer", "user", 0, 3)

	r := shopRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/shop/transactions", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.Transaction]
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Items) != 0 {
		t.Errorf("want empty, got %d", len(resp.Items))
	}
}

func TestGetMyTransactions_AfterPurchase(t *testing.T) {
	initTestDB(t)
	iid := seedShopItem(t, "卡槽", 10, models.ItemTypeCardSlot, 1)
	uid := seedUser(t, "buyer", "user", 100, 3)

	// Make a purchase first.
	r := shopRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/shop/purchase", map[string]any{"item_id": iid}))
	if w.Code != http.StatusOK {
		t.Fatalf("purchase failed: %d %s", w.Code, w.Body.String())
	}

	// Now get transactions.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/shop/transactions", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.Transaction]
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Items) != 1 {
		t.Errorf("want 1 transaction, got %d", len(resp.Items))
	}
}

func TestGetMyTransactions_PaginatesSecondPage(t *testing.T) {
	initTestDB(t)
	iid := seedShopItem(t, "金币包", 1, models.ItemTypeCoins, 10)
	uid := seedUser(t, "buyer", "user", 1000, 3)

	r := shopRouter(uid)
	for i := 0; i < 25; i++ {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("POST", "/shop/purchase", map[string]any{"item_id": iid}))
		if w.Code != http.StatusOK {
			t.Fatalf("purchase %d failed: %d %s", i, w.Code, w.Body.String())
		}
	}

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/shop/transactions?page=2&page_size=20", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.Transaction]
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Items) != 5 {
		t.Errorf("want 5 items, got %d", len(resp.Items))
	}
	if resp.Total != 25 || resp.TotalPages != 2 {
		t.Errorf("total=%d totalPages=%d, want 25/2", resp.Total, resp.TotalPages)
	}
}

func purchaseCode(r *gin.Engine, itemID uint) int {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/shop/purchase", map[string]any{"item_id": itemID}))
	return w.Code
}

func transactionCount(t *testing.T, userID uint) int64 {
	t.Helper()
	var n int64
	if err := models.DB.Model(&models.Transaction{}).Where("user_id = ?", userID).Count(&n).Error; err != nil {
		t.Fatalf("count transactions: %v", err)
	}
	return n
}

// NOTE: 余额只够买一次时，并发下单必须恰好成交一次，不能因为各自读到旧余额而都扣款成功。
func TestPG_PurchaseItem_ConcurrentPurchasesNeverOverdraw(t *testing.T) {
	initPGTestDB(t)
	slot := seedShopItem(t, "卡槽扩充", 60, models.ItemTypeCardSlot, 1)
	uid := seedUser(t, "buyer", "user", 100, 3)
	r := shopRouter(uid)

	codes := make([]int, 5)
	runConcurrently(len(codes), func(i int) { codes[i] = purchaseCode(r, slot) })

	ok, poor := 0, 0
	for _, code := range codes {
		switch code {
		case http.StatusOK:
			ok++
		case http.StatusPaymentRequired:
			poor++
		}
	}
	if ok != 1 || poor != len(codes)-1 {
		t.Fatalf("want 1 success and %d 402, got codes %v", len(codes)-1, codes)
	}
	var u models.User
	if err := models.DB.First(&u, uid).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	if u.Coins != 40 || u.CardSlots != 4 {
		t.Errorf("coins=%d card_slots=%d, want 40 and 4", u.Coins, u.CardSlots)
	}
	if n := transactionCount(t, uid); n != 1 {
		t.Errorf("transactions = %d, want 1", n)
	}
}

// NOTE: 买卡槽和买金币包混着并发，金币和卡槽数都用表达式增减，不能互相覆盖对方的结果。
func TestPG_PurchaseItem_MixedConcurrentPurchasesKeepBalance(t *testing.T) {
	initPGTestDB(t)
	slot := seedShopItem(t, "卡槽扩充", 100, models.ItemTypeCardSlot, 1)
	pack := seedShopItem(t, "金币包", 50, models.ItemTypeCoins, 80)
	uid := seedUser(t, "buyer", "user", 1000, 3)
	r := shopRouter(uid)

	items := []uint{slot, slot, slot, pack, pack}
	codes := make([]int, len(items))
	runConcurrently(len(items), func(i int) { codes[i] = purchaseCode(r, items[i]) })
	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("purchase %d got %d, want 200 (codes %v)", i, code, codes)
		}
	}

	var u models.User
	if err := models.DB.First(&u, uid).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	// NOTE: 期望余额 = 1000 - 3*100 - 2*50 + 2*80，卡槽 = 3 + 3。
	if u.Coins != 760 || u.CardSlots != 6 {
		t.Errorf("coins=%d card_slots=%d, want 760 and 6", u.Coins, u.CardSlots)
	}
	if n := transactionCount(t, uid); n != int64(len(items)) {
		t.Errorf("transactions = %d, want %d", n, len(items))
	}
}
