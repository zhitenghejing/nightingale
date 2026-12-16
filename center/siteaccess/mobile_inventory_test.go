package siteaccess

import (
	"net/http"
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/cmdb"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMobileInventoryPermissionsAndScope(t *testing.T) {
	s, _, actor := fixture(t)
	store := &cmdb.Store{DB: s.db}
	require.NoError(t, store.Migrate())
	r := gin.New()
	s.Register(r, nil)
	const base = prefix + "/machine/mobile/cmdb/"
	read := func(section string, status int) string {
		return string(serve(t, r, newRequest(t, s, actor, http.MethodGet, base+section, "", ""), status))
	}
	read("access", http.StatusForbidden) // web signature
	actor.Channel, actor.GrantID = "mobile", "grant-2"
	require.JSONEq(t, `{"permissions":{"read":false}}`, read("access", 200))
	read("devices", 403)
	read("catalog", 403)
	permit := func(op string) {
		require.NoError(t, s.db.Create(&models.RoleOperation{RoleName: managedRole, Operation: op}).Error)
	}
	permit("/targets/cmdb")
	require.JSONEq(t, `{"permissions":{"read":true}}`, read("access", 200))
	const id = "0f23e2f0-0000-4000-8000-000000000001"
	require.NoError(t, s.db.Model(&cmdb.Asset{}).Create(map[string]any{
		"id": id, "serial": "test-1", "version": 1, "deleted": false,
		"payload": `{"serial":"test-1","hostname":"test","businessIp":"10.20.1.1","expire":"2027-01-05","password":"private","disks":[{"model":"SSD","secret":"private"}]}`,
	}).Error)
	data := read("devices", 200)
	require.Contains(t, data, "2027-01-05")
	require.Contains(t, data, "SSD")
	require.NotContains(t, data, "private")
	require.JSONEq(t, `{"list":[],"next":""}`, read("devices?cursor="+id, 200))
	read("devices?cursor=bad", 400)
	require.JSONEq(t, `{"rooms":[],"racks":[]}`, read("catalog", 200))
	read("rack-alerts", 403)
	permit("/targets/racks")
	require.NoError(t, s.db.Model(&models.AlertCurEvent{}).Where("id IN ?", []int{1, 2}).Updates(map[string]any{"target_ident": "10.20.1.1", "severity": 1}).Error)
	alerts := read("rack-alerts", 200)
	require.Contains(t, alerts, "known")
	require.NotContains(t, alerts, "secret")
	require.NoError(t, s.db.Where("role_name = ? AND operation = ?", managedRole, "/targets/cmdb").Delete(&models.RoleOperation{}).Error)
	read("devices", 403)
	read("rack-alerts", 403)
}
