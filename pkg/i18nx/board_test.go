package i18nx

import "testing"

func TestDuplicateBoardNameTranslation(t *testing.T) {
	Init(t.TempDir())
	if got := Translate("zh_CN", "Name duplicate"); got != "仪表盘名称已存在" {
		t.Fatalf("duplicate board message: %s", got)
	}
}
