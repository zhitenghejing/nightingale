package cmdb

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func lifecycleResponse(t *testing.T, api *API, user User, method, path, body string, status int) Document {
	t.Helper()
	w := httptest.NewRecorder()
	api.ServeUser(w, httptest.NewRequest(method, "/api/cmdb/"+path, strings.NewReader(body)), user)
	require.Equal(t, status, w.Code, w.Body.String())
	var envelope struct {
		Data Document `json:"dat"`
		Err  string   `json:"err"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	if status == http.StatusOK {
		require.Empty(t, envelope.Err)
	}
	return envelope.Data
}

func TestAssetLifecycleFromIntakeThroughDisposal(t *testing.T) {
	s := fixture(t)
	var monitorExit error
	a := &API{Store: s, CheckMonitorExit: func(*gorm.DB, string) error { return monitorExit }}
	operator := User{ID: 1, Admin: true, Name: "operator"}
	reviewer := User{ID: 2, Admin: true, Name: "reviewer"}
	reader := User{ID: 3}
	require.NoError(t, s.DB.Create(&Access{UserID: reader.ID, Read: true}).Error)

	device := lifecycleResponse(t, a, operator, "POST", "devices", `{"customer":"医院","serial":"Life-01","beginLifecycle":true}`, 200)
	id := str(device, "id")
	path := "lifecycle/" + id
	write := func(who User, action, expected string, payload Document, status int) {
		t.Helper()
		payload["action"], payload["version"], payload["reason"] = action, device["version"], "work order"
		got := lifecycleResponse(t, a, who, "POST", path, encode(payload), status)
		if status == 200 {
			require.Equal(t, id, str(got, "id"))
			require.Equal(t, expected, lifecycleOf(got).State)
			device = got
		}
	}
	require.Equal(t, received, lifecycleOf(device).State)
	write(reader, "accept", "", Document{"owner": "库管", "location": "备件库"}, 403)
	write(operator, "accept", inStock, Document{"owner": "库管", "location": "备件库"}, 200)

	blocker := save(t, s, asset("blocker", 10, 11), true)
	write(operator, "install", "", Document{"owner": "现场", "rackId": "rack", "uStart": 10, "uEnd": 11}, 400)
	write(operator, "install", pendingUse, Document{"owner": "现场", "rackId": "rack", "uStart": 12, "uEnd": 13}, 200)
	changed := Document{"id": id, "version": device["version"], "customer": "医院", "serial": "Life-01", "rackId": "rack2", "uStart": 1, "uEnd": 2}
	lifecycleResponse(t, a, operator, "PUT", "devices/"+id, encode(changed), 400)
	write(operator, "commission", "", Document{}, 400)
	write(operator, "commission", inUse, Document{"evidence": "监控样本确认"}, 200)
	write(operator, "move", inUse, Document{"owner": "现场", "rackId": "rack2", "uStart": 1, "uEnd": 2}, 200)
	lifecycleResponse(t, a, operator, "POST", "delete", encode([]Document{device}), 400)

	write(operator, "request_retire", inUse, Document{}, 200)
	write(operator, "approve", "", Document{}, 400)
	write(reviewer, "approve", retiring, Document{}, 200)
	require.Error(t, s.Write(func(tx *gorm.DB) error {
		// Admission normally takes its own write lock in a collection transaction.
		return CheckMonitorAdmission(tx, id, true)
	}))
	write(operator, "confirm_retire", "", Document{"evidence": "未下架"}, 400)
	write(operator, "unrack", retiring, Document{"location": "待处置区"}, 200)
	monitorExit = errors.New("采集器未确认")
	write(operator, "confirm_retire", "", Document{"evidence": "业务已退出"}, 400)
	monitorExit = nil
	write(operator, "confirm_retire", retired, Document{"evidence": "退出已确认"}, 200)
	require.Empty(t, str(device, "rackId"))
	write(operator, "request_disposal", "", Document{}, 400)
	write(operator, "request_disposal", retired, Document{"evidence": "处置工单 17", "method": "回收", "recipient": "回收人员"}, 200)
	write(reviewer, "approve", disposed, Document{}, 200)

	view := lifecycleResponse(t, a, reader, "GET", path, "", 200)
	require.Empty(t, view["actions"])
	history := view["history"].([]interface{})
	require.Len(t, history, 11)
	entry := history[0].(map[string]interface{})
	require.Equal(t, "approve", entry["action"])
	require.Equal(t, "reviewer", entry["actor"])
	require.Equal(t, "处置工单 17", entry["request"].(map[string]interface{})["evidence"])
	require.NoError(t, s.DB.First(&Asset{}, "id = ?", str(blocker, "id")).Error)
}

func TestLifecycleAdoptionPreservesLegacyAndStaleVersion(t *testing.T) {
	s := fixture(t)
	a := &API{Store: s}
	user := User{ID: 1, Admin: true}
	legacy := asset("legacy", 8, 9)
	legacy["lifecycle"] = "备用"
	legacy[lifecycleKey] = Document{"state": disposed}
	d := save(t, s, legacy, true)
	require.Empty(t, lifecycleOf(d).State)
	require.Equal(t, "备用", str(d, "lifecycle"))
	id := str(d, "id")
	request := `{"action":"adopt","version":1,"state":"in_use","owner":"现场","reason":"已核对实物"}`
	created := lifecycleResponse(t, a, user, "POST", "lifecycle/"+id, request, 200)
	require.Equal(t, 8, num(created, "uStart"))
	lifecycleResponse(t, a, user, "POST", "lifecycle/"+id, request, 400)
	created["lifecycle"], created[lifecycleKey], created["hostname"] = "已处置", Document{"state": disposed}, "edited"
	saved := lifecycleResponse(t, a, user, "PUT", "devices/"+id, encode(created), 200)
	require.Equal(t, inUse, lifecycleOf(saved).State)
	require.Equal(t, "edited", str(saved, "hostname"))
}
