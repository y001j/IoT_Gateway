package api

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/v3/internal/plugin"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
	"github.com/y001j/IoT_Gateway/v3/pkg/southbound"
)

func (h *ControlHandler) manager(c *gin.Context) *plugin.Manager {
	if m, ok := h.services.PluginManager.(*plugin.Manager); ok && m != nil {
		return m
	}
	h.ErrorResponse(c, http.StatusServiceUnavailable, "设备管理服务不可用")
	return nil
}

func accountCreatedAt(c *gin.Context) string {
	current, _ := c.Get("user")
	if user, ok := current.(*models.User); ok && !user.CreatedAt.IsZero() {
		return user.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	return ""
}

func requestedDevice(c *gin.Context) plugin.DeviceIdentity {
	return plugin.DeviceIdentity{Adapter: c.Query("adapter"), DeviceID: c.Query("device_id")}
}

func (h *ControlHandler) listDevices(c *gin.Context) {
	m := h.manager(c)
	if m == nil {
		return
	}
	devices := m.DeviceInventory()
	registrations, err := m.DeviceRegistrations(c.Request.Context())
	if err != nil {
		log.Warn().Err(err).Msg("读取设备台账失败")
	}
	seen := make(map[plugin.DeviceIdentity]bool, len(devices))
	for _, d := range devices {
		seen[d.DeviceIdentity] = true
	}
	instances := make(map[string]plugin.InstanceStatus)
	for _, inst := range m.InstanceStatuses() {
		if inst.Kind == string(plugin.TypeAdapter) {
			instances[inst.Name] = inst
		}
	}
	for id, registration := range registrations {
		if registration.Registered && !registration.Deleted && !seen[id] {
			devices = append(devices, m.RegisteredDevice(id, instances[id.Adapter]))
		}
	}
	sort.Slice(devices, func(i, j int) bool {
		if devices[i].Adapter != devices[j].Adapter {
			return devices[i].Adapter < devices[j].Adapter
		}
		return devices[i].DeviceID < devices[j].DeviceID
	})
	search := strings.ToLower(strings.TrimSpace(c.Query("search")))
	filtered := make([]plugin.Device, 0, len(devices))
	for _, d := range devices {
		registration := registrations[d.DeviceIdentity]
		if registration.Deleted {
			continue
		}
		d.Metadata, d.Registered, d.Revision = registration.DeviceMetadata, registration.Registered, registration.Revision
		if status := c.Query("status"); status != "" && d.Status != status {
			continue
		}
		if protocol := c.Query("protocol"); protocol != "" && d.Protocol != protocol {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(strings.Join([]string{d.DeviceID, d.Adapter, d.Metadata.Name, d.Metadata.Group, d.Metadata.Location}, " ")), search) {
			continue
		}
		d.Points = nil
		filtered = append(filtered, d)
	}
	page, limit := h.GetPaginationParams(c)
	offset := min(page-1, len(filtered)/limit+1) * limit
	start := min(offset, len(filtered))
	h.SuccessResponse(c, gin.H{"items": filtered[start:min(start+limit, len(filtered))], "total": len(filtered),
		"metadata_available": err == nil})
}

func (h *ControlHandler) getDevice(c *gin.Context) {
	m := h.manager(c)
	if m == nil {
		return
	}
	d, profile, err, ok := resolveDevice(c, m, requestedDevice(c))
	if !ok {
		h.ErrorResponse(c, http.StatusNotFound, "设备不存在")
		return
	}

	isAdmin, isOperator := h.HasRole(c, "admin"), c.GetString("role") == "operator"
	userID := h.GetUserID(c)
	for i := range d.Points {
		p := &d.Points[i]
		p.CanWrite = err == nil && p.Writable && d.Status != "stopped" &&
			(isAdmin || isOperator && profile.Allows(userID, accountCreatedAt(c), p.Key))
	}
	h.SuccessResponse(c, d)
}

func (h *ControlHandler) getDeviceProfile(c *gin.Context) {
	m := h.manager(c)
	if m == nil {
		return
	}
	_, profile, err, ok := resolveDevice(c, m, requestedDevice(c))
	if !ok && err == nil {
		h.ErrorResponse(c, http.StatusNotFound, "设备不存在")
		return
	}
	if err != nil {
		h.ErrorResponse(c, http.StatusServiceUnavailable, "设备台账不可用")
		return
	}
	h.SuccessResponse(c, profile)
}

func (h *ControlHandler) saveDeviceProfile(c *gin.Context) {
	m := h.manager(c)
	if m == nil {
		return
	}
	id := requestedDevice(c)
	device, current, err, ok := resolveDevice(c, m, id)
	if err != nil {
		h.deviceMutationError(c, err)
		return
	}
	if !ok {
		h.ErrorResponse(c, http.StatusNotFound, "设备不存在")
		return
	}
	var profile plugin.DeviceProfile
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
	if err := c.ShouldBindJSON(&profile); err != nil {
		h.ErrorResponse(c, http.StatusBadRequest, "设备台账格式无效")
		return
	}
	if profile.Revision != current.Revision {
		h.deviceMutationError(c, plugin.ErrDeviceProfileConflict)
		return
	}
	profile.Registered, profile.Deleted = current.Registered, false
	if validationError := h.validateDeviceProfile(device, &profile); validationError != "" {
		h.ErrorResponse(c, http.StatusBadRequest, validationError)
		return
	}
	if profile.Grants == nil {
		profile.Grants = []plugin.DeviceGrant{}
	}
	profile, err = m.SaveDeviceProfile(c.Request.Context(), id, profile)
	if err != nil {
		h.deviceMutationError(c, err)
		return
	}

	h.SuccessResponse(c, profile)
}

func resolveDevice(c *gin.Context, m *plugin.Manager, id plugin.DeviceIdentity) (plugin.Device, plugin.DeviceProfile, error, bool) {
	profile, err := m.DeviceProfile(c.Request.Context(), id)
	if profile.Deleted {
		return plugin.Device{}, profile, err, false
	}
	d, found := m.DeviceDetail(id)
	if !found && profile.Registered {
		instance, _ := deviceAdapter(m, id.Adapter)
		d, found = m.RegisteredDevice(id, instance), true
	}
	d.Metadata, d.Registered, d.Revision = profile.DeviceMetadata, profile.Registered, profile.Revision
	return d, profile, err, found
}

func deviceAdapter(m *plugin.Manager, name string) (plugin.InstanceStatus, bool) {
	for _, inst := range m.InstanceStatuses() {
		if inst.Kind == string(plugin.TypeAdapter) && inst.Name == name {
			return inst, true
		}
	}
	return plugin.InstanceStatus{}, false
}

func (h *ControlHandler) listDeviceAdapters(c *gin.Context) {
	m := h.manager(c)
	if m == nil {
		return
	}
	items := make([]gin.H, 0)
	for _, inst := range m.InstanceStatuses() {
		if inst.Kind == string(plugin.TypeAdapter) {
			items = append(items, gin.H{"name": inst.Name, "protocol": inst.Type})
		}
	}
	h.SuccessResponse(c, items)
}

func (h *ControlHandler) createDevice(c *gin.Context) {
	m := h.manager(c)
	if m == nil {
		return
	}
	var req struct {
		plugin.DeviceIdentity
		plugin.DeviceMetadata
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if err := c.ShouldBindJSON(&req); err != nil ||
		req.Adapter == "" || req.DeviceID == "" || len(req.DeviceID) > 256 ||
		strings.TrimSpace(req.DeviceID) != req.DeviceID || strings.ContainsFunc(req.DeviceID, unicode.IsControl) {
		h.ErrorResponse(c, http.StatusBadRequest, "请选择适配器，并填写有效的设备 ID")
		return
	}
	id := req.DeviceIdentity
	instance, exists := deviceAdapter(m, id.Adapter)
	if !exists {
		h.ErrorResponse(c, http.StatusBadRequest, "适配器实例不存在")
		return
	}
	_, current, err, exists := resolveDevice(c, m, id)
	if err != nil {
		h.deviceMutationError(c, err)
		return
	}
	if exists {
		h.ErrorResponse(c, http.StatusConflict, "设备已存在，可在设备详情中编辑")
		return
	}
	profile := plugin.DeviceProfile{DeviceRegistration: plugin.DeviceRegistration{
		Registered: true, Revision: current.Revision, DeviceMetadata: req.DeviceMetadata,
	}, Grants: []plugin.DeviceGrant{}}
	if reason := h.validateDeviceProfile(plugin.Device{}, &profile); reason != "" {
		h.ErrorResponse(c, http.StatusBadRequest, reason)
		return
	}
	saved, err := m.SaveDeviceProfile(c.Request.Context(), id, profile)
	if err != nil {
		h.deviceMutationError(c, err)
		return
	}
	d := m.RegisteredDevice(id, instance)
	d.Metadata, d.Registered, d.Revision = saved.DeviceMetadata, true, saved.Revision
	h.SuccessResponseWithCode(c, http.StatusCreated, d)
}

func (h *ControlHandler) deleteDevice(c *gin.Context) {
	m := h.manager(c)
	if m == nil {
		return
	}
	id := requestedDevice(c)
	revision, err := strconv.ParseInt(c.Query("revision"), 10, 64)
	if err != nil || revision < 0 || revision == 1<<63-1 {
		h.ErrorResponse(c, http.StatusBadRequest, "必须指定有效的设备版本")
		return
	}
	_, current, err, exists := resolveDevice(c, m, id)
	if err != nil {
		h.deviceMutationError(c, err)
		return
	}
	if !exists {
		h.ErrorResponse(c, http.StatusNotFound, "设备不存在")
		return
	}
	if revision != current.Revision {
		h.deviceMutationError(c, plugin.ErrDeviceProfileConflict)
		return
	}
	tombstone := plugin.DeviceProfile{DeviceRegistration: plugin.DeviceRegistration{Revision: revision, Deleted: true}, Grants: []plugin.DeviceGrant{}}
	if _, err := m.SaveDeviceProfile(c.Request.Context(), id, tombstone); err != nil {
		h.deviceMutationError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *ControlHandler) deviceMutationError(c *gin.Context, err error) {
	if errors.Is(err, plugin.ErrDeviceProfileConflict) {
		h.ErrorResponse(c, http.StatusConflict, err.Error())
		return
	}
	log.Error().Err(err).Msg("设备台账操作失败")
	h.ErrorResponse(c, http.StatusServiceUnavailable, "设备台账暂不可用")
}

func (h *ControlHandler) validateDeviceProfile(device plugin.Device, profile *plugin.DeviceProfile) string {
	if profile.Revision < 0 || profile.Revision == 1<<63-1 {
		return "台账版本无效"
	}
	if len(profile.Name) > 256 || len(profile.Location) > 256 || len(profile.Group) > 256 || len(profile.Notes) > 4000 {
		return "名称、位置、分组最多 256 字节，备注最多 4000 字节"
	}
	if len(profile.Grants) > 100 {
		return "每个设备最多可为 100 个操作员授权"
	}
	operatorIDs := make(map[string]bool)
	writable := make(map[string]bool)
	for _, p := range device.Points {
		writable[p.Key] = p.Writable
	}
	for i := range profile.Grants {
		grant := &profile.Grants[i]
		userID, err := strconv.Atoi(grant.UserID)
		if err != nil || userID <= 0 || strconv.Itoa(userID) != grant.UserID || operatorIDs[grant.UserID] {
			return "授权必须选择不同的操作员账号"
		}
		user, err := h.services.Auth.GetProfile(userID)
		if err != nil || user == nil || (user.Role != "operator" && user.Role != southbound.ControlAccountRole) || user.CreatedAt.IsZero() {
			return "授权只能分配给操作员或平台控制账号"
		}
		operatorIDs[grant.UserID] = true
		grant.AccountCreatedAt = user.CreatedAt.UTC().Format(time.RFC3339Nano)
		for _, key := range grant.Keys {
			if !writable[key] {
				return "授权点位必须属于当前设备并已配置为可写"
			}
		}
		if len(grant.Keys) == 0 && device.WritableCount == 0 {
			return "当前设备没有已配置为可写的点位"
		}
	}
	return ""
}

func (h *ControlHandler) listOperators(c *gin.Context) {
	// 一次读取避免内存用户库无序迭代时的分页重复。
	users, _, err := h.services.Auth.ListUsers(0, 10000)
	if err != nil {
		h.ErrorResponse(c, http.StatusServiceUnavailable, "用户列表不可用")
		return
	}
	items := make([]gin.H, 0)
	for _, u := range users {
		if u.Role == "operator" || u.Role == southbound.ControlAccountRole {
			items = append(items, gin.H{"id": strconv.Itoa(u.ID), "username": u.Username})
		}
	}
	h.SuccessResponse(c, items)
}

func (h *ControlHandler) getControlRecords(c *gin.Context) {
	m := h.manager(c)
	if m == nil {
		return
	}
	page, limit := h.GetPaginationParams(c)
	f := plugin.ControlRecordFilter{DeviceIdentity: requestedDevice(c), Source: c.Query("source"),
		Limit: limit + 1, Offset: min(page-1, 10001/limit+1) * limit}
	if !h.HasRole(c, "admin") {
		f.UserID, f.AccountCreatedAt = h.GetUserID(c), accountCreatedAt(c)
		if f.UserID == "" || f.AccountCreatedAt == "" {
			h.ErrorResponse(c, http.StatusForbidden, "无法识别当前账号")
			return
		}
	}
	for _, rf := range []struct {
		name string
		out  *time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if raw := c.Query(rf.name); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				h.ErrorResponse(c, http.StatusBadRequest, "时间必须采用 RFC3339 格式")
				return
			}
			*rf.out = t
		}
	}
	if !f.To.IsZero() && f.To.Before(f.From) {
		h.ErrorResponse(c, http.StatusBadRequest, "结束时间不能早于开始时间")
		return
	}
	records, err := m.ControlRecords(c.Request.Context(), f)
	if err != nil {
		log.Warn().Err(err).Msg("查询设备控制记录失败")
		h.ErrorResponse(c, http.StatusServiceUnavailable, "设备控制记录不可用")
		return
	}
	h.SuccessResponse(c, gin.H{"items": records[:min(len(records), limit)], "has_more": len(records) > limit})
}
