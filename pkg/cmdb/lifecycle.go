package cmdb

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const lifecycleKey = "lifecycleRecord"

const (
	received   = "received"
	inStock    = "in_stock"
	pendingUse = "pending_use"
	inUse      = "in_use"
	repairing  = "repairing"
	retiring   = "retiring"
	retired    = "retired"
	disposed   = "disposed"
)

var lifecycleLabels = map[string]string{
	received: "到货待验", inStock: "在库", pendingUse: "待投用", inUse: "在用",
	repairing: "维修中", retiring: "待退役", retired: "已退役", disposed: "已处置",
}

type lifecycleRequest struct {
	Kind      string `json:"kind"`
	Applicant int64  `json:"applicant"`
	Actor     string `json:"actor,omitempty"`
	Reason    string `json:"reason"`
	Evidence  string `json:"evidence,omitempty"`
	Recipient string `json:"recipient,omitempty"`
	Method    string `json:"method,omitempty"`
}

type lifecycleRecord struct {
	State         string            `json:"state"`
	Owner         string            `json:"owner,omitempty"`
	Location      string            `json:"location,omitempty"`
	PreviousState string            `json:"previousState,omitempty"`
	Unracked      bool              `json:"unracked,omitempty"`
	Request       *lifecycleRequest `json:"request,omitempty"`
}

type lifecycleInput struct {
	Action    string `json:"action"`
	Version   int    `json:"version"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
	Evidence  string `json:"evidence"`
	Owner     string `json:"owner"`
	Location  string `json:"location"`
	RackID    string `json:"rackId"`
	Start     int    `json:"uStart"`
	End       int    `json:"uEnd"`
	Recipient string `json:"recipient"`
	Method    string `json:"method"`
}

type lifecycleEvent struct {
	Reason   string            `json:"reason,omitempty"`
	Evidence string            `json:"evidence,omitempty"`
	Actor    string            `json:"actor,omitempty"`
	Request  *lifecycleRequest `json:"request,omitempty"`
}

func lifecycleOf(doc Document) lifecycleRecord {
	var out lifecycleRecord
	if value, ok := doc[lifecycleKey].(lifecycleRecord); ok {
		return value
	}
	if value, ok := doc[lifecycleKey]; ok {
		_ = json.Unmarshal([]byte(encode(value)), &out)
	}
	return out
}

func setLifecycle(doc Document, record lifecycleRecord) {
	doc[lifecycleKey] = record
	doc["lifecycle"] = lifecycleLabels[record.State]
}

func clearPlacement(doc Document) {
	for _, key := range []string{"rackId", "room", "rack", "uStart", "uEnd"} {
		delete(doc, key)
	}
}

func (input *lifecycleInput) trimAndValidate() error {
	for _, value := range []*string{&input.Reason, &input.Evidence, &input.Owner, &input.Location, &input.Recipient, &input.Method} {
		*value = strings.TrimSpace(*value)
		if len(*value) > 1200 {
			return errors.New("生命周期说明或凭证编号过长")
		}
	}
	if input.Version < 1 || input.Reason == "" {
		return errors.New("请填写操作原因并使用当前设备版本")
	}
	return nil
}

func availableLifecycleActions(record lifecycleRecord, user User) []string {
	if record.Request != nil {
		out := []string{}
		if user.ID == record.Request.Applicant {
			return append(out, "withdraw")
		}
		if user.Admin {
			return append(out, "approve", "reject")
		}
		return out
	}
	switch record.State {
	case "":
		return []string{"adopt"}
	case received:
		return []string{"accept"}
	case inStock:
		return []string{"install", "repair", "request_retire"}
	case pendingUse:
		return []string{"commission", "move", "return"}
	case inUse:
		return []string{"move", "return", "repair", "request_retire"}
	case repairing:
		return []string{"repair_complete", "return"}
	case retiring:
		if record.Unracked {
			return []string{"confirm_retire"}
		}
		return []string{"unrack", "confirm_retire", "cancel_retire"}
	case retired:
		return []string{"request_disposal"}
	default:
		return []string{}
	}
}

func (input lifecycleInput) place(doc Document, record *lifecycleRecord) error {
	if input.Owner == "" {
		return errors.New("请填写设备责任人")
	}
	clearPlacement(doc)
	if input.RackID != "" {
		if input.Start < 1 || input.End < input.Start {
			return errors.New("请填写实际安装的起止 U 位")
		}
		doc["rackId"], doc["uStart"], doc["uEnd"] = input.RackID, float64(input.Start), float64(input.End)
		record.Location = ""
	} else {
		if input.Location == "" || input.Start != 0 || input.End != 0 {
			return errors.New("请选择实际柜位，或填写非上架设备的实际位置")
		}
		record.Location = input.Location
	}
	record.Owner = input.Owner
	return nil
}

func (input lifecycleInput) apply(doc Document, old Asset, record *lifecycleRecord, user User) error {
	switch input.Action {
	case "adopt":
		if input.Owner == "" || (input.State != received && input.State != inStock && input.State != inUse) {
			return errors.New("请确认当前状态和设备责任人")
		}
		if old.RackID != "" && input.State != inUse {
			return errors.New("已有机柜绑定的设备请按当前在用事实纳管，或先核对原柜位")
		}
		if old.RackID == "" && input.Location == "" {
			return errors.New("请填写实际位置")
		}
		record.State, record.Owner, record.Location = input.State, input.Owner, input.Location
	case "accept", "return":
		if input.Owner == "" || input.Location == "" {
			return errors.New("请填写接收人和实际保管位置")
		}
		if input.Action == "return" && input.Evidence == "" {
			return errors.New("请记录下架和监控安排的核对结果")
		}
		clearPlacement(doc)
		record.State, record.Owner, record.Location = inStock, input.Owner, input.Location
		record.PreviousState = ""
	case "install", "move":
		if err := input.place(doc, record); err != nil {
			return err
		}
		if input.Action == "install" {
			record.State = pendingUse
		}
	case "commission":
		if input.Evidence == "" {
			return errors.New("请填写业务验收和监控样本核验结果，或批准的例外单号")
		}
		record.State = inUse
	case "repair":
		record.PreviousState, record.State = record.State, repairing
		if input.Location != "" {
			clearPlacement(doc)
			record.Location = input.Location
		}
	case "repair_complete":
		if input.Evidence == "" {
			return errors.New("请填写维修验收结果")
		}
		if record.PreviousState == inStock {
			if input.Location == "" {
				return errors.New("请填写维修验收后的保管位置")
			}
			record.State, record.Location = inStock, input.Location
		} else if old.Start > 0 {
			record.State = inUse
		} else {
			if err := input.place(doc, record); err != nil {
				return err
			}
			record.State = pendingUse
		}
		record.PreviousState = ""
	case "request_retire", "request_disposal":
		if input.Action == "request_disposal" && (input.Evidence == "" || input.Recipient == "" || input.Method == "") {
			return errors.New("请填写处置方式、接收人及处置或交接凭证")
		}
		record.Request = &lifecycleRequest{
			Kind: input.Action, Applicant: user.ID, Actor: user.Name, Reason: input.Reason,
			Evidence: input.Evidence, Recipient: input.Recipient, Method: input.Method,
		}
	case "approve", "reject", "withdraw":
		if input.Action == "approve" {
			if record.Request.Kind == "request_retire" {
				record.PreviousState, record.State = record.State, retiring
			} else {
				record.State = disposed
			}
		}
		record.Request = nil
	case "unrack":
		if input.Location == "" {
			return errors.New("请填写设备实际搬离后的保管位置")
		}
		clearPlacement(doc)
		record.Location, record.Unracked = input.Location, true
	case "confirm_retire":
		if old.RackID != "" || input.Evidence == "" {
			return errors.New("请先确认实际下架，并填写业务退出及监控退出的核验结果")
		}
		record.State, record.PreviousState, record.Unracked = retired, "", false
	case "cancel_retire":
		record.State, record.PreviousState = record.PreviousState, ""
	}
	return nil
}

func (a *API) applyLifecycle(id string, user User, input lifecycleInput) (Document, error) {
	if err := input.trimAndValidate(); err != nil {
		return nil, err
	}
	var saved Document
	err := a.Store.Write(func(tx *gorm.DB) error {
		var old Asset
		if err := tx.Take(&old, "id = ? AND deleted = ?", id, false).Error; err != nil {
			return err
		}
		if old.Version != input.Version {
			return errors.New("设备已修改，请刷新后重试")
		}
		doc := decode(old)
		record := lifecycleOf(doc)
		allowed := false
		for _, action := range availableLifecycleActions(record, user) {
			if input.Action == action {
				allowed = true
				break
			}
		}
		if !allowed {
			return errors.New("当前状态或权限不允许此生命周期操作")
		}
		event := lifecycleEvent{Actor: user.Name, Reason: input.Reason, Evidence: input.Evidence, Request: record.Request}
		if err := input.apply(doc, old, &record, user); err != nil {
			return err
		}
		if input.Action == "confirm_retire" && a.CheckMonitorExit != nil {
			if err := a.CheckMonitorExit(tx, id); err != nil {
				return err
			}
		}
		if input.Action == "request_retire" || input.Action == "request_disposal" {
			event.Request = record.Request
		}
		setLifecycle(doc, record)
		var err error
		saved, err = a.Store.save(tx, doc, user.ID, false, "lifecycle."+input.Action, &event)
		return err
	})
	return saved, err
}

type lifecycleHistoryEntry struct {
	ID              uint64 `json:"id"`
	Action          string `json:"action"`
	UserID          int64  `json:"userId"`
	CreatedAt       string `json:"createdAt"`
	Before          string `json:"before,omitempty"`
	After           string `json:"after,omitempty"`
	BeforePlacement string `json:"beforePlacement,omitempty"`
	AfterPlacement  string `json:"afterPlacement,omitempty"`
	lifecycleEvent
}

func documentPlacement(doc Document) string {
	if str(doc, "rackId") == "" {
		return lifecycleOf(doc).Location
	}
	position := str(doc, "room") + " / " + str(doc, "rack")
	if start, end := num(doc, "uStart"), num(doc, "uEnd"); start > 0 && end > 0 {
		position += fmt.Sprintf(" %dU–%dU", start, end)
	}
	return position
}

func (a *API) lifecycleDetails(id string, user User, canEdit bool, before uint64) (Document, error) {
	var old Asset
	if err := a.Store.DB.Take(&old, "id = ? AND deleted = ?", id, false).Error; err != nil {
		return nil, err
	}
	var changes []Change
	q := a.Store.DB.Where("asset_id = ? AND action LIKE ?", id, "lifecycle.%")
	if before > 0 {
		q = q.Where("id < ?", before)
	}
	if err := q.Order("id DESC").Limit(21).Find(&changes).Error; err != nil {
		return nil, err
	}
	var next uint64
	if len(changes) > 20 {
		changes = changes[:20]
		next = changes[19].ID
	}
	history := make([]lifecycleHistoryEntry, 0, len(changes))
	for _, change := range changes {
		var beforeDoc, afterDoc Document
		_ = json.Unmarshal([]byte(change.Before), &beforeDoc)
		_ = json.Unmarshal([]byte(change.After), &afterDoc)
		row := lifecycleHistoryEntry{
			ID: change.ID, Action: strings.TrimPrefix(change.Action, "lifecycle."), UserID: change.UserID,
			CreatedAt: change.CreatedAt.Format("2006-01-02T15:04:05Z07:00"), Before: str(beforeDoc, "lifecycle"), After: str(afterDoc, "lifecycle"),
			BeforePlacement: documentPlacement(beforeDoc), AfterPlacement: documentPlacement(afterDoc),
		}
		_ = json.Unmarshal([]byte(encode(afterDoc["lifecycleEvent"])), &row.lifecycleEvent)
		history = append(history, row)
	}
	doc := decode(old)
	actions := []string{}
	if canEdit {
		actions = availableLifecycleActions(lifecycleOf(doc), user)
	}
	return Document{"version": old.Version, "actions": actions, "history": history, "next": next, "record": doc[lifecycleKey]}, nil
}

// CheckMonitorAdmission serializes new bindings and reactivation with retirement.
func CheckMonitorAdmission(tx *gorm.DB, id string, newBinding bool) error {
	if err := lockAssets(tx); err != nil {
		return err
	}
	var asset Asset
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&asset, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) && !newBinding {
			return nil
		}
		return err
	}
	if newBinding && asset.Deleted {
		return errors.New("关联资产不可用")
	}
	state := lifecycleOf(decode(asset)).State
	switch state {
	case retiring, retired, disposed:
		return fmt.Errorf("设备处于%s，不能新增或启用监控绑定", lifecycleLabels[state])
	default:
		return nil
	}
}
