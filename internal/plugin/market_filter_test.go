package plugin

import "testing"

func TestHiddenMarketEntry(t *testing.T) {
	for _, id := range []string{
		"reims.agent",
		"official.lang.zh-tw",
		"community.lang.ko-kr",
		"abadx.lang.es-es",
		"community.lang.ar-sa",
		"yfl520.theme.wallpaper-studio",
	} {
		if !hiddenMarketEntry(MarketEntry{ID: id}) {
			t.Errorf("%s should be hidden from the marketplace", id)
		}
	}
	if hiddenMarketEntry(MarketEntry{ID: "official.lang.ja-jp"}) {
		t.Error("ja-JP language pack should remain visible")
	}
}
