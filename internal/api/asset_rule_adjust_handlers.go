package api

import (
	"net/http"
	"sort"
	"strconv"

	"github.com/loglens/loglens/internal/store"
)

// assetAdjust 是「资产规则库调整」统一列表里的一条记录。
// kind=level 来自 event_level_overrides；kind=field_map 来自 asset_field_map_overrides；
// kind=classify 来自 asset_classify_overrides（按字段取值判定类型/归类/等级）。
// 前端只认这一套字段，不关心底层三张表。
type assetAdjust struct {
	ID          int64             `json:"id"`
	Kind        string            `json:"kind"`
	HostIP      string            `json:"host_ip"`
	Scope       string            `json:"scope"`
	MatchKey    string            `json:"match_key"`
	Risk        int               `json:"risk,omitempty"`
	FieldMap    map[string]string `json:"field_map,omitempty"`
	MatchField  string            `json:"match_field,omitempty"`
	MatchOp     string            `json:"match_op,omitempty"`
	MatchValue  string            `json:"match_value,omitempty"`
	SetCategory string            `json:"set_category,omitempty"`
	SetEvent    string            `json:"set_event,omitempty"`
	SetRisk     int               `json:"set_risk,omitempty"`
	// 解析编辑：补字段 / 覆盖字段 / 重写摘要（kind=classify 时生效）
	ExtractPattern string            `json:"extract_pattern,omitempty"`
	SetFields      map[string]string `json:"set_fields,omitempty"`
	SetSummary     string            `json:"set_summary,omitempty"`
	Note           string            `json:"note"`
	Enabled     bool              `json:"enabled"`
	CreatedAt   interface{}       `json:"created_at"`
	UpdatedAt   interface{}       `json:"updated_at"`
}

// handleAssetRuleAdjusts 合并等级覆盖与字段映射调整为一条统一列表。
func (s *Server) handleAssetRuleAdjusts(w http.ResponseWriter, r *http.Request) {
	items := []assetAdjust{}
	if levels, err := s.Store.ListLevelOverrides(r.Context()); err == nil {
		for _, o := range levels {
			items = append(items, assetAdjust{
				ID: o.ID, Kind: "level", HostIP: o.HostIP, Scope: o.Scope, MatchKey: o.MatchKey,
				Risk: o.Risk, Note: o.Note, Enabled: o.Enabled,
				CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt,
			})
		}
	}
	if maps, err := s.Store.ListAssetFieldMaps(r.Context()); err == nil {
		for _, o := range maps {
			items = append(items, assetAdjust{
				ID: o.ID, Kind: "field_map", HostIP: o.HostIP, Scope: o.Scope, MatchKey: o.MatchKey,
				FieldMap: o.FieldMap, Note: o.Note, Enabled: o.Enabled,
				CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt,
			})
		}
	}
	if cls, err := s.Store.ListAssetClassifies(r.Context()); err == nil {
		for _, o := range cls {
			items = append(items, assetAdjust{
				ID: o.ID, Kind: "classify", HostIP: o.HostIP, Scope: o.Scope, MatchKey: o.MatchKey,
				MatchField: o.MatchField, MatchOp: o.MatchOp, MatchValue: o.MatchValue,
				SetCategory: o.SetCategory, SetEvent: o.SetEvent, SetRisk: o.SetRisk,
				ExtractPattern: o.ExtractPattern, SetFields: o.SetFields, SetSummary: o.SetSummary,
				Note: o.Note, Enabled: o.Enabled,
				CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt,
			})
		}
	}
	// 资产 IP → 作用域（窄在前）→ 类型 → 匹配键，便于值班扫读。
	scopeRank := map[string]int{"parser": 0, "event": 1, "host": 2}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.HostIP != b.HostIP {
			return a.HostIP < b.HostIP
		}
		if scopeRank[a.Scope] != scopeRank[b.Scope] {
			return scopeRank[a.Scope] < scopeRank[b.Scope]
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.MatchKey < b.MatchKey
	})
	ok(w, map[string]interface{}{"items": items})
}

type assetAdjustInput struct {
	Kind        string            `json:"kind"`
	HostIP      string            `json:"host_ip"`
	Scope       string            `json:"scope"`
	MatchKey    string            `json:"match_key"`
	Risk        int               `json:"risk"`
	FieldMap    map[string]string `json:"field_map"`
	MatchField  string            `json:"match_field"`
	MatchOp     string            `json:"match_op"`
	MatchValue  string            `json:"match_value"`
	SetCategory string            `json:"set_category"`
	SetEvent    string            `json:"set_event"`
	SetRisk     int               `json:"set_risk"`
	ExtractPattern string            `json:"extract_pattern"`
	SetFields      map[string]string `json:"set_fields"`
	SetSummary     string            `json:"set_summary"`
	Note           string            `json:"note"`
	Enabled     bool              `json:"enabled"`
}

// handleAssetRuleAdjustSave 新增/更新一条调整，按 kind 分发到对应存储。
func (s *Server) handleAssetRuleAdjustSave(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	var in assetAdjustInput
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	user := currentUser(r).Username
	ip := clientIP(r)
	switch in.Kind {
	case "level":
		if in.Risk < 0 || in.Risk > 7 {
			fail(w, http.StatusBadRequest, "日志等级须在 0-7 之间")
			return
		}
		item, err := s.Store.UpsertLevelOverride(r.Context(), &store.LevelOverride{
			HostIP: in.HostIP, Scope: in.Scope, MatchKey: in.MatchKey,
			Risk: in.Risk, Note: in.Note, Enabled: in.Enabled,
		})
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Store.Audit(r.Context(), user, "asset_rule_adjust.level.set", ip,
			map[string]interface{}{"ip": item.HostIP, "scope": item.Scope, "key": item.MatchKey, "risk": item.Risk})
		ok(w, map[string]interface{}{"item": item})
	case "field_map":
		item, err := s.Store.UpsertAssetFieldMap(r.Context(), &store.AssetFieldMapOverride{
			HostIP: in.HostIP, Scope: in.Scope, MatchKey: in.MatchKey,
			FieldMap: in.FieldMap, Note: in.Note, Enabled: in.Enabled,
		})
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Store.Audit(r.Context(), user, "asset_rule_adjust.field_map.set", ip,
			map[string]interface{}{"ip": item.HostIP, "scope": item.Scope, "key": item.MatchKey, "field_map": item.FieldMap})
		ok(w, map[string]interface{}{"item": item})
	case "classify":
		item, err := s.Store.UpsertAssetClassify(r.Context(), &store.AssetClassifyOverride{
			HostIP: in.HostIP, Scope: in.Scope, MatchKey: in.MatchKey,
			MatchField: in.MatchField, MatchOp: in.MatchOp, MatchValue: in.MatchValue,
			SetCategory: in.SetCategory, SetEvent: in.SetEvent, SetRisk: in.SetRisk,
			ExtractPattern: in.ExtractPattern, SetFields: in.SetFields, SetSummary: in.SetSummary,
			Note: in.Note, Enabled: in.Enabled,
		})
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Store.Audit(r.Context(), user, "asset_rule_adjust.classify.set", ip,
			map[string]interface{}{"ip": item.HostIP, "field": item.MatchField, "value": item.MatchValue,
				"category": item.SetCategory, "event": item.SetEvent, "risk": item.SetRisk})
		ok(w, map[string]interface{}{"item": item})
	default:
		fail(w, http.StatusBadRequest, "调整类型只能是 level、field_map 或 classify")
	}
}

// handleAssetRuleAdjustUpdate 按 kind + id 更新一条调整。
func (s *Server) handleAssetRuleAdjustUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in assetAdjustInput
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "请求参数错误")
		return
	}
	user := currentUser(r).Username
	ip := clientIP(r)
	switch in.Kind {
	case "level":
		if in.Risk < 0 || in.Risk > 7 {
			fail(w, http.StatusBadRequest, "日志等级须在 0-7 之间")
			return
		}
		o := &store.LevelOverride{
			ID: id, HostIP: in.HostIP, Scope: in.Scope, MatchKey: in.MatchKey,
			Risk: in.Risk, Note: in.Note, Enabled: in.Enabled,
		}
		if err := s.Store.UpdateLevelOverride(r.Context(), o); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Store.Audit(r.Context(), user, "asset_rule_adjust.level.update", ip,
			map[string]interface{}{"id": id, "risk": in.Risk})
	case "field_map":
		o := &store.AssetFieldMapOverride{
			ID: id, HostIP: in.HostIP, Scope: in.Scope, MatchKey: in.MatchKey,
			FieldMap: in.FieldMap, Note: in.Note, Enabled: in.Enabled,
		}
		if err := s.Store.UpdateAssetFieldMap(r.Context(), o); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Store.Audit(r.Context(), user, "asset_rule_adjust.field_map.update", ip,
			map[string]interface{}{"id": id, "field_map": in.FieldMap})
	case "classify":
		o := &store.AssetClassifyOverride{
			ID: id, HostIP: in.HostIP, Scope: in.Scope, MatchKey: in.MatchKey,
			MatchField: in.MatchField, MatchOp: in.MatchOp, MatchValue: in.MatchValue,
			SetCategory: in.SetCategory, SetEvent: in.SetEvent, SetRisk: in.SetRisk,
			ExtractPattern: in.ExtractPattern, SetFields: in.SetFields, SetSummary: in.SetSummary,
			Note: in.Note, Enabled: in.Enabled,
		}
		if err := s.Store.UpdateAssetClassify(r.Context(), o); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Store.Audit(r.Context(), user, "asset_rule_adjust.classify.update", ip,
			map[string]interface{}{"id": id, "field": in.MatchField, "value": in.MatchValue})
	default:
		fail(w, http.StatusBadRequest, "调整类型只能是 level、field_map 或 classify")
		return
	}
	ok(w, map[string]interface{}{"updated": id})
}

// handleAssetRuleAdjustDelete 按 kind + id 删除一条调整。
func (s *Server) handleAssetRuleAdjustDelete(w http.ResponseWriter, r *http.Request) {
	if !requireRole(w, r, "admin", "operator") {
		return
	}
	kind := r.PathValue("kind")
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var err error
	switch kind {
	case "level":
		err = s.Store.DeleteLevelOverride(r.Context(), id)
	case "field_map":
		err = s.Store.DeleteAssetFieldMap(r.Context(), id)
	case "classify":
		err = s.Store.DeleteAssetClassify(r.Context(), id)
	default:
		fail(w, http.StatusBadRequest, "调整类型只能是 level、field_map 或 classify")
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Store.Audit(r.Context(), currentUser(r).Username, "asset_rule_adjust.delete", clientIP(r),
		map[string]interface{}{"kind": kind, "id": id})
	ok(w, map[string]interface{}{"deleted": id})
}
