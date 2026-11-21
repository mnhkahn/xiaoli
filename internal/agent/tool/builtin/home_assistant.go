package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/gorilla/websocket"
)

// Credentials are server configuration only, never tool arguments.
type HomeAssistantConfig struct {
	URL   string
	Token string `json:"-"`
}

func (c HomeAssistantConfig) Enabled() bool {
	return strings.TrimSpace(c.URL) != "" && strings.TrimSpace(c.Token) != ""
}

type HomeAssistantTool struct {
	config HomeAssistantConfig
	name   string
}

func NewHomeAssistantTools(c HomeAssistantConfig) []tool.BaseTool {
	if !c.Enabled() {
		return nil
	}
	return []tool.BaseTool{&HomeAssistantTool{c, "ha_devices"}, &HomeAssistantTool{c, "ha_commands"}, &HomeAssistantTool{c, "ha_control"}}
}

func (t *HomeAssistantTool) Info(context.Context) (*schema.ToolInfo, error) {
	p := map[string]*schema.ParameterInfo{}
	desc := "List Home Assistant physical devices, rooms, entity types, current states and attributes. Use query to find a device by name, room, device_id or entity_id. Entities without a device are listed separately."
	switch t.name {
	case "ha_devices":
		p["query"] = &schema.ParameterInfo{Type: schema.String, Desc: "Optional case-insensitive name, room, type or ID filter"}
	case "ha_commands":
		desc = "Discover actual Home Assistant operations and parameter schemas for an entity or a device. Inspect entity attributes for supported modes and ranges. Read-only sensors have no commands. Do not invent operations."
		p["entity_id"] = &schema.ParameterInfo{Type: schema.String, Desc: "Exact entity ID from ha_devices; provide entity_id or device_id"}
		p["device_id"] = &schema.ParameterInfo{Type: schema.String, Desc: "Physical device ID from ha_devices"}
	case "ha_control":
		desc = "Control one exact Home Assistant entity after discovering it with ha_devices/ha_commands. Only use operations and parameters supported by that entity and requested by the user. Returns service acceptance and observed state; acceptance alone does not prove a physical effect. Never retry a timed-out action automatically."
		p["entity_id"] = &schema.ParameterInfo{Type: schema.String, Required: true, Desc: "One exact existing entity ID"}
		p["command"] = &schema.ParameterInfo{Type: schema.String, Required: true, Desc: "Discovered domain.service, e.g. light.turn_on"}
		p["data"] = &schema.ParameterInfo{Type: schema.Object, Desc: "Operation parameters only; no target/entity_id/device_id/area_id/label_id"}
	}
	return &schema.ToolInfo{Name: t.name, Desc: desc, ParamsOneOf: schema.NewParamsOneOfByParams(p)}, nil
}

type haArgs struct {
	Query    string         `json:"query"`
	EntityID string         `json:"entity_id"`
	DeviceID string         `json:"device_id"`
	Command  string         `json:"command"`
	Data     map[string]any `json:"data"`
}
type haState struct {
	EntityID    string         `json:"entity_id"`
	State       string         `json:"state"`
	Attributes  map[string]any `json:"attributes"`
	LastUpdated string         `json:"last_updated,omitempty"`
}
type haDevice struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	NameByUser   string `json:"name_by_user"`
	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
	AreaID       string `json:"area_id"`
	DisabledBy   any    `json:"disabled_by"`
}
type haEntity struct {
	EntityID   string `json:"entity_id"`
	DeviceID   string `json:"device_id"`
	AreaID     string `json:"area_id"`
	DisabledBy any    `json:"disabled_by"`
}
type haArea struct {
	AreaID string `json:"area_id"`
	Name   string `json:"name"`
}
type haEntityView struct {
	haState
	Type string `json:"type"`
	Area string `json:"area,omitempty"`
}
type haDeviceView struct {
	ID           string         `json:"device_id"`
	Name         string         `json:"name"`
	Manufacturer string         `json:"manufacturer,omitempty"`
	Model        string         `json:"model,omitempty"`
	Area         string         `json:"area,omitempty"`
	Types        []string       `json:"types"`
	Entities     []haEntityView `json:"entities"`
}
type haService struct {
	Response    map[string]any            `json:"response,omitempty"`
	Name        string                    `json:"name,omitempty"`
	Description string                    `json:"description,omitempty"`
	Fields      map[string]map[string]any `json:"fields"`
	Target      map[string]any            `json:"target"`
}
type haServices map[string]map[string]haService

type haWire struct {
	ID      int             `json:"id"`
	Type    string          `json:"type"`
	Success bool            `json:"success"`
	Result  json.RawMessage `json:"result"`
	Error   struct {
		Code string `json:"code"`
	} `json:"error"`
}
type haConnection struct {
	conn *websocket.Conn
	id   int
	stop func() bool
}

func connectHA(ctx context.Context, cfg HomeAssistantConfig) (*haConnection, error) {
	u, err := url.Parse(strings.TrimSpace(cfg.URL))
	if err != nil || u == nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("invalid Home Assistant URL; use http(s) origin without credentials")
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/websocket"
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	c, resp, err := d.DialContext(ctx, u.String(), nil)
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		return nil, errors.New("Home Assistant connection failed; check URL and tunnel availability")
	}
	h := &haConnection{conn: c}
	h.stop = context.AfterFunc(ctx, func() { c.Close() })
	ok := false
	defer func() {
		if !ok {
			h.close()
		}
	}()
	c.SetReadLimit(8 << 20)
	deadline := time.Now().Add(25 * time.Second)
	if end, yes := ctx.Deadline(); yes && end.Before(deadline) {
		deadline = end
	}
	c.SetReadDeadline(deadline)
	c.SetWriteDeadline(deadline)
	var msg haWire
	if err = c.ReadJSON(&msg); err != nil || msg.Type != "auth_required" {
		return nil, errors.New("Home Assistant authentication handshake failed")
	}
	if err = c.WriteJSON(map[string]any{"type": "auth", "access_token": cfg.Token}); err != nil {
		return nil, errors.New("Home Assistant authentication write failed")
	}
	if err = c.ReadJSON(&msg); err != nil || msg.Type != "auth_ok" {
		return nil, errors.New("Home Assistant authentication failed; check XIAOLI_HA_TOKEN")
	}
	ok = true
	return h, nil
}
func (h *haConnection) close() { h.stop(); h.conn.Close() }
func (h *haConnection) call(kind string, params map[string]any, out any) error {
	h.id++
	m := map[string]any{"id": h.id, "type": kind}
	for k, v := range params {
		m[k] = v
	}
	if err := h.conn.WriteJSON(m); err != nil {
		if kind == "call_service" {
			return errors.New("Home Assistant call_service: write failed (control outcome may be unknown; do not automatically retry)")
		}
		return fmt.Errorf("Home Assistant %s: connection write failed", kind)
	}
	for {
		var msg haWire
		if err := h.conn.ReadJSON(&msg); err != nil {
			return fmt.Errorf("Home Assistant %s: response unavailable (control outcome may be unknown; do not automatically retry)", kind)
		}
		if msg.ID != h.id || msg.Type != "result" {
			continue
		}
		if !msg.Success { // Do not echo remote messages, which can include secrets in service data.
			return fmt.Errorf("Home Assistant %s failed (%s)", kind, safeHACode(msg.Error.Code))
		}
		if out != nil {
			if err := json.Unmarshal(msg.Result, out); err != nil {
				return fmt.Errorf("Home Assistant %s returned invalid data", kind)
			}
		}
		return nil
	}
}

var haIdentifier = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+$`)
var haErrorCode = regexp.MustCompile(`^[a-z_]+$`)

func safeHACode(s string) string {
	if haErrorCode.MatchString(s) {
		return s
	}
	return "request_failed"
}
func haJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func (t *HomeAssistantTool) InvokableRun(ctx context.Context, raw string, _ ...tool.Option) (string, error) {
	var a haArgs
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&a); err != nil {
		return "", errors.New("invalid Home Assistant arguments")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return "", errors.New("invalid Home Assistant arguments")
	}
	if t.name == "ha_control" && (!haIdentifier.MatchString(a.EntityID) || !haIdentifier.MatchString(a.Command)) {
		return "", errors.New("entity_id and command must be exact domain.name identifiers")
	}
	if t.name == "ha_commands" && (a.EntityID == "") == (a.DeviceID == "") {
		return "", errors.New("provide exactly one of entity_id or device_id")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	h, err := connectHA(ctx, t.config)
	if err != nil {
		return "", err
	}
	defer h.close()
	var states []haState
	if err = h.call("get_states", nil, &states); err != nil {
		return "", err
	}
	if t.name == "ha_control" {
		return t.control(h, a, states)
	}
	var devices []haDevice
	var entities []haEntity
	var areas []haArea
	if err = h.call("config/device_registry/list", nil, &devices); err != nil {
		return "", err
	}
	if err = h.call("config/entity_registry/list", nil, &entities); err != nil {
		return "", err
	}
	if err = h.call("config/area_registry/list", nil, &areas); err != nil {
		return "", err
	}
	views, standalone := haInventory(states, devices, entities, areas)
	if t.name == "ha_devices" {
		q := strings.ToLower(strings.TrimSpace(a.Query))
		found := []haDeviceView{}
		other := []haEntityView{}
		for _, d := range views {
			if q == "" || strings.Contains(strings.ToLower(haJSON(d)), q) {
				found = append(found, d)
			}
		}
		for _, e := range standalone {
			if q == "" || strings.Contains(strings.ToLower(haJSON(e)), q) {
				other = append(other, e)
			}
		}
		return haJSON(map[string]any{"devices": found, "standalone_entities": other}), nil
	}
	selected := []haEntityView{}
	for _, d := range views {
		for _, e := range d.Entities {
			if a.DeviceID == d.ID || a.EntityID == e.EntityID {
				selected = append(selected, e)
			}
		}
	}
	for _, e := range standalone {
		if a.EntityID == e.EntityID {
			selected = append(selected, e)
		}
	}
	if len(selected) == 0 {
		return "", errors.New("no active entities found; refresh ha_devices")
	}
	var services haServices
	if err = h.call("get_services", nil, &services); err != nil {
		return "", err
	}
	result := []any{}
	for _, e := range selected {
		result = append(result, map[string]any{"entity": e, "commands": haCommands(e.haState, services)})
	}
	return haJSON(map[string]any{"entities": result}), nil
}

func haInventory(states []haState, devices []haDevice, entities []haEntity, areas []haArea) ([]haDeviceView, []haEntityView) {
	areaNames := map[string]string{}
	for _, a := range areas {
		areaNames[a.AreaID] = a.Name
	}
	registry := map[string]haEntity{}
	for _, e := range entities {
		registry[e.EntityID] = e
	}
	views := []haDeviceView{}
	byID := map[string]int{}
	for _, d := range devices {
		if d.DisabledBy != nil {
			continue
		}
		name := d.NameByUser
		if name == "" {
			name = d.Name
		}
		byID[d.ID] = len(views)
		views = append(views, haDeviceView{ID: d.ID, Name: name, Manufacturer: d.Manufacturer, Model: d.Model, Area: areaNames[d.AreaID], Types: []string{}, Entities: []haEntityView{}})
	}
	other := []haEntityView{}
	for _, s := range states {
		r := registry[s.EntityID]
		if r.DisabledBy != nil {
			continue
		}
		v := haEntityView{haState: s, Type: strings.SplitN(s.EntityID, ".", 2)[0], Area: areaNames[r.AreaID]}
		if i, ok := byID[r.DeviceID]; ok {
			if v.Area == "" {
				v.Area = views[i].Area
			}
			views[i].Entities = append(views[i].Entities, v)
			found := false
			for _, t := range views[i].Types {
				if t == v.Type {
					found = true
				}
			}
			if !found {
				views[i].Types = append(views[i].Types, v.Type)
			}
		} else {
			other = append(other, v)
		}
	}
	for i := range views {
		sort.Strings(views[i].Types)
		sort.Slice(views[i].Entities, func(a, b int) bool { return views[i].Entities[a].EntityID < views[i].Entities[b].EntityID })
	}
	sort.Slice(views, func(i, j int) bool { return views[i].ID < views[j].ID })
	sort.Slice(other, func(i, j int) bool { return other[i].EntityID < other[j].EntityID })
	return views, other
}

// HA target selectors are OR across entity filters; nested feature lists are AND.
func haMatches(state haState, filter map[string]any) bool {
	for k, v := range filter {
		switch k {
		case "domain":
			if !haContains(v, strings.SplitN(state.EntityID, ".", 2)[0]) {
				return false
			}
		case "device_class":
			if !haContains(v, state.Attributes["device_class"]) {
				return false
			}
		case "supported_features":
			features, _ := state.Attributes["supported_features"].(float64)
			options, ok := v.([]any)
			if !ok {
				options = []any{v}
			}
			matched := false
			for _, option := range options {
				all, ok := option.([]any)
				if !ok {
					all = []any{option}
				}
				yes := true
				for _, f := range all {
					n, ok := f.(float64)
					if !ok || n <= 0 || int64(features)&int64(n) != int64(n) {
						yes = false
					}
				}
				if yes {
					matched = true
				}
			}
			if !matched {
				return false
			}
		case "attribute":
			attrs, ok := v.(map[string]any)
			if !ok {
				return false
			}
			for key, want := range attrs {
				actual := state.Attributes[key]
				list, ok := actual.([]any)
				if !ok {
					list = []any{actual}
				}
				matched := false
				for _, av := range list {
					if haContains(want, av) {
						matched = true
					}
				}
				if !matched {
					return false
				}
			}
		default:
			return false // Unknown selector constraints must not broaden control.
		}
	}
	return true
}
func haContains(want, actual any) bool {
	if list, ok := want.([]any); ok {
		for _, v := range list {
			if haContains(v, actual) {
				return true
			}
		}
		return false
	}
	return fmt.Sprint(want) == fmt.Sprint(actual)
}
func haTargetMatches(s haState, target map[string]any) bool {
	if target == nil {
		return false
	}
	raw, ok := target["entity"]
	if !ok {
		return len(target) == 0
	}
	filters, ok := raw.([]any)
	if !ok {
		filters = []any{raw}
	}
	for _, f := range filters {
		if m, ok := f.(map[string]any); ok && haMatches(s, m) {
			return true
		}
	}
	return false
}

// A cross-domain integration action must explicitly target this entity domain.
func haExplicitDomainMatch(s haState, target map[string]any) bool {
	raw := target["entity"]
	filters, ok := raw.([]any)
	if !ok {
		filters = []any{raw}
	}
	for _, f := range filters {
		if m, ok := f.(map[string]any); ok {
			if _, explicit := m["domain"]; explicit && haMatches(s, m) {
				return true
			}
		}
	}
	return false
}

func haCommands(s haState, services haServices) map[string]haService {
	result := map[string]haService{}
	domain := strings.SplitN(s.EntityID, ".", 2)[0]
	for serviceDomain, domainServices := range services {
		for name, service := range domainServices {
			if serviceDomain != domain && !haExplicitDomainMatch(s, service.Target) {
				continue
			}
			if !haTargetMatches(s, service.Target) {
				continue
			}
			fields := map[string]map[string]any{}
			for key, field := range service.Fields {
				if filter, ok := field["filter"].(map[string]any); ok && !haMatches(s, filter) {
					continue
				}
				fields[key] = field
			}
			service.Fields = fields
			result[serviceDomain+"."+name] = service
		}
	}
	return result
}
func (t *HomeAssistantTool) control(h *haConnection, a haArgs, states []haState) (string, error) {
	var state *haState
	for i := range states {
		if states[i].EntityID == a.EntityID {
			state = &states[i]
			break
		}
	}
	if state == nil {
		return "", errors.New("entity not found; refresh ha_devices")
	}
	if state.State == "unavailable" || state.State == "unknown" {
		return "", errors.New("entity is unavailable or unknown; control was not sent")
	}
	var services haServices
	if err := h.call("get_services", nil, &services); err != nil {
		return "", err
	}
	command, ok := haCommands(*state, services)[a.Command]
	if !ok {
		return "", errors.New("command is not supported by this entity; inspect ha_commands")
	}
	for key := range a.Data {
		switch key {
		case "entity_id", "device_id", "area_id", "label_id", "target":
			return "", errors.New("service data cannot override the target")
		}
		field, ok := command.Fields[key]
		if !ok {
			return "", fmt.Errorf("unsupported parameter %s; inspect ha_commands", key)
		}
		if err := haValidateParameter(key, a.Data[key], field); err != nil {
			return "", err
		}
	}
	for key, field := range command.Fields {
		if required, _ := field["required"].(bool); required {
			if value, ok := a.Data[key]; !ok || value == nil {
				return "", fmt.Errorf("required parameter %s is missing", key)
			}
		}
	}
	parts := strings.SplitN(a.Command, ".", 2)
	params := map[string]any{"domain": parts[0], "service": parts[1], "target": map[string]any{"entity_id": a.EntityID}, "service_data": a.DataOrEmpty()}
	if command.Response != nil {
		params["return_response"] = true
	}
	var serviceResult map[string]any
	if err := h.call("call_service", params, &serviceResult); err != nil {
		return "", err
	}
	result := map[string]any{"accepted": true, "entity_id": a.EntityID, "command": a.Command, "before": state, "physical_effect_confirmed": false}
	if response, exists := serviceResult["response"]; exists {
		result["service_response"] = response
	}
	var after []haState
	if err := h.call("get_states", nil, &after); err != nil {
		result["state_readback_error"] = err.Error()
	} else {
		for _, s := range after {
			if s.EntityID == a.EntityID {
				result["observed_state"] = s
				break
			}
		}
		if result["observed_state"] == nil {
			result["state_readback_error"] = "entity missing after accepted service call"
		}
	}
	return haJSON(result), nil
}
func (a haArgs) DataOrEmpty() map[string]any {
	if a.Data == nil {
		return map[string]any{}
	}
	return a.Data
}

// HA remains the final validator for integration-specific payloads. Check simple
// selector constraints here so invalid scalar values never cause a device action.
func haValidateParameter(name string, value any, field map[string]any) error {
	selector, _ := field["selector"].(map[string]any)
	invalid := func() error { return fmt.Errorf("invalid parameter %s; inspect ha_commands for allowed values", name) }
	if raw, exists := selector["number"]; exists {
		n, ok := value.(float64)
		if !ok {
			return invalid()
		}
		limits, _ := raw.(map[string]any)
		if min, ok := limits["min"].(float64); ok && n < min {
			return invalid()
		}
		if max, ok := limits["max"].(float64); ok && n > max {
			return invalid()
		}
	}
	if _, exists := selector["boolean"]; exists {
		if _, ok := value.(bool); !ok {
			return invalid()
		}
	}
	return nil
}
