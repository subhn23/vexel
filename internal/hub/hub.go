package hub

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"vexel/internal/store"
	"vexel/internal/ws"
)

const maxPendingTVs = 32

// ServerMessage is sent from the Go Control Centre to a TV player.
type ServerMessage struct {
	Type        string             `json:"type"`             // "sync", "command", "ping", "cast_start", "cast_stop", "pending", "admitted", "rejected"
	Action      string             `json:"action,omitempty"` // "pause", "resume", "next", "prev", "reload", "mute", "unmute", "volume", "power_off", "reboot"
	Value       any                `json:"value,omitempty"`
	Spec        *store.PlaySpec    `json:"spec,omitempty"`
	Items       []*store.MediaItem `json:"items,omitempty"`
	TVName      string             `json:"tvName,omitempty"`
	CastID      string             `json:"castId,omitempty"`
	Label       string             `json:"label,omitempty"`
	TempID      string             `json:"tempId,omitempty"`
	PairingCode string             `json:"pairingCode,omitempty"`
	DeviceID    string             `json:"deviceId,omitempty"`
	DeviceToken string             `json:"deviceToken,omitempty"`
	Reason      string             `json:"reason,omitempty"`
}

// PlayerInbound is received by Go from a TV player over WebSocket.
type PlayerInbound struct {
	Type        string               `json:"type"` // "hello", "status", "pong", "ping"
	DeviceID    string               `json:"deviceId"`
	DeviceToken string               `json:"deviceToken,omitempty"`
	DisplayType string               `json:"displayType"` // "consumer", "signage", "browser"
	Model       string               `json:"model"`
	MAC         string               `json:"mac"`
	Status      store.PlaybackStatus `json:"status"`
}

// PendingTVInfo describes an unapproved TV waiting for admin admission.
type PendingTVInfo struct {
	TempID      string    `json:"tempId"`
	PairingCode string    `json:"pairingCode"`
	IP          string    `json:"ip"`
	MAC         string    `json:"mac,omitempty"`
	DisplayType string    `json:"displayType"`
	Model       string    `json:"model,omitempty"`
	ConnectedAt time.Time `json:"connectedAt"`
	KnownAs     string    `json:"knownAs,omitempty"` // existing display this approval would reconnect
}

type pendingClient struct {
	info        PendingTVInfo
	preferredID string
	conn        *ws.Conn
}

type playerClient struct {
	id     string
	conn   *ws.Conn
	frames chan []byte
	done   chan struct{}
}

func newPlayerClient(id string, conn *ws.Conn) *playerClient {
	pc := &playerClient{
		id:     id,
		conn:   conn,
		frames: make(chan []byte, 1),
		done:   make(chan struct{}),
	}
	go pc.frameLoop()
	return pc
}

func (pc *playerClient) frameLoop() {
	for {
		select {
		case <-pc.done:
			return
		case frame := <-pc.frames:
			if err := pc.conn.WriteBinary(frame); err != nil {
				return
			}
		}
	}
}

// enqueueFrame drops any unsent older frame so slow Wi-Fi TVs always show the newest frame.
func (pc *playerClient) enqueueFrame(frame []byte) {
	select {
	case pc.frames <- frame:
	default:
		select {
		case <-pc.frames:
		default:
		}
		select {
		case pc.frames <- frame:
		default:
		}
	}
}

func (pc *playerClient) close() {
	select {
	case <-pc.done:
	default:
		close(pc.done)
	}
	_ = pc.conn.Close()
}

type castSession struct {
	id      string
	label   string
	targets map[string]bool
}

type adminClient struct {
	userID string
	conn   *ws.Conn
	out    chan []byte
	done   chan struct{}
}

func newAdminClient(userID string, conn *ws.Conn, onErr func(*ws.Conn)) *adminClient {
	ac := &adminClient{
		userID: userID,
		conn:   conn,
		out:    make(chan []byte, 1),
		done:   make(chan struct{}),
	}
	go func() {
		for {
			select {
			case <-ac.done:
				return
			case msg := <-ac.out:
				if err := ac.conn.WriteText(msg); err != nil {
					onErr(ac.conn)
					return
				}
			}
		}
	}()
	return ac
}

func (ac *adminClient) enqueue(msg []byte) {
	select {
	case ac.out <- msg:
	default:
		select {
		case <-ac.out:
		default:
		}
		select {
		case ac.out <- msg:
		default:
		}
	}
}

func (ac *adminClient) close() {
	select {
	case <-ac.done:
	default:
		close(ac.done)
	}
	_ = ac.conn.Close()
}

// Hub coordinates live WebSocket connections for TV players, pending TVs, casters, and portal users.
type Hub struct {
	mu      sync.RWMutex
	players map[string]*playerClient
	pending map[string]*pendingClient
	admins  map[*ws.Conn]*adminClient
	casts   map[string]*castSession
	store   *store.Store
}

// New creates a new WebSocket Hub backed by Store.
func New(st *store.Store) *Hub {
	return &Hub{
		players: make(map[string]*playerClient),
		pending: make(map[string]*pendingClient),
		admins:  make(map[*ws.Conn]*adminClient),
		casts:   make(map[string]*castSession),
		store:   st,
	}
}

// RegisterPending places an unauthenticated TV socket into the bounded pending-admission queue.
func (h *Hub) RegisterPending(preferredID, ip, mac, displayType, model string, conn *ws.Conn) PendingTVInfo {
	tempID := newTempID()
	code := newPairingCode()
	info := PendingTVInfo{
		TempID:      tempID,
		PairingCode: code,
		IP:          ip,
		MAC:         mac,
		DisplayType: displayType,
		Model:       model,
		ConnectedAt: time.Now(),
	}
	pc := &pendingClient{
		info:        info,
		preferredID: preferredID,
		conn:        conn,
	}

	var evicted *pendingClient
	h.mu.Lock()
	for k, existing := range h.pending {
		if existing.conn == conn {
			delete(h.pending, k)
		}
	}
	if len(h.pending) >= maxPendingTVs {
		var oldestKey string
		var oldestTime time.Time
		for k, item := range h.pending {
			if oldestKey == "" || item.info.ConnectedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = item.info.ConnectedAt
			}
		}
		if oldestKey != "" {
			evicted = h.pending[oldestKey]
			delete(h.pending, oldestKey)
		}
	}
	h.pending[tempID] = pc
	h.mu.Unlock()

	if evicted != nil {
		_ = evicted.conn.Close()
	}
	_ = conn.WriteJSON(ServerMessage{
		Type:        "pending",
		TempID:      tempID,
		PairingCode: code,
	})
	h.BroadcastAdminState()
	return info
}

// UpdatePendingInfo updates metadata on a pending TV connection when its hello frame arrives.
func (h *Hub) UpdatePendingInfo(conn *ws.Conn, preferredID, mac, displayType, model string) {
	h.mu.Lock()
	changed := false
	for _, pc := range h.pending {
		if pc.conn == conn {
			if preferredID != "" {
				pc.preferredID = preferredID
			}
			if mac != "" {
				pc.info.MAC = mac
			}
			if displayType != "" && displayType != "unknown" {
				pc.info.DisplayType = displayType
			}
			if model != "" {
				pc.info.Model = model
			}
			changed = true
			break
		}
	}
	h.mu.Unlock()
	if changed {
		h.BroadcastAdminState()
	}
}

// ListPending returns all pending TVs awaiting admin approval.
func (h *Hub) ListPending() []PendingTVInfo {
	h.mu.RLock()
	out := make([]PendingTVInfo, 0, len(h.pending))
	for _, pc := range h.pending {
		info := pc.info
		if tv, ok := h.store.KnownTV(pc.preferredID, info.MAC); ok {
			info.KnownAs = tv.Name
		}
		out = append(out, info)
	}
	h.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].ConnectedAt.Before(out[j].ConnectedAt)
	})
	return out
}

// ApprovePending admits a pending TV, issues its per-device token, and starts playback sync.
func (h *Hub) ApprovePending(tempID, name, group string) (*store.TV, error) {
	h.mu.Lock()
	pc, ok := h.pending[tempID]
	if ok {
		delete(h.pending, tempID)
	}
	h.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("pending tv %q not found or disconnected", tempID)
	}

	tv, tok, err := h.store.ApprovePendingTV(
		pc.preferredID,
		pc.info.IP,
		pc.info.MAC,
		pc.info.DisplayType,
		pc.info.Model,
		name,
		group,
	)
	if err != nil {
		_ = pc.conn.Close()
		h.BroadcastAdminState()
		return nil, err
	}

	_ = pc.conn.WriteJSON(ServerMessage{
		Type:        "admitted",
		DeviceID:    tv.ID,
		DeviceToken: tok,
	})
	h.RegisterPlayer(tv.ID, pc.conn)
	h.SyncTV(tv.ID)
	return tv, nil
}

// RejectPending rejects and disconnects a pending TV.
func (h *Hub) RejectPending(tempID string) error {
	h.mu.Lock()
	pc, ok := h.pending[tempID]
	if ok {
		delete(h.pending, tempID)
	}
	h.mu.Unlock()
	if !ok {
		return fmt.Errorf("pending tv %q not found", tempID)
	}
	_ = pc.conn.WriteJSON(ServerMessage{
		Type:   "rejected",
		Reason: "Admission rejected by administrator",
	})
	_ = pc.conn.Close()
	h.BroadcastAdminState()
	return nil
}

// PlayerIDForConn returns the approved TV ID for conn if it has been admitted.
func (h *Hub) PlayerIDForConn(conn *ws.Conn) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for id, pc := range h.players {
		if pc.conn == conn {
			return id
		}
	}
	return ""
}

// UnregisterConn detaches conn whether it is an approved player or a pending TV.
func (h *Hub) UnregisterConn(conn *ws.Conn) {
	h.mu.Lock()
	var removedPending bool
	for k, pc := range h.pending {
		if pc.conn == conn {
			delete(h.pending, k)
			removedPending = true
		}
	}
	var removedPlayerID string
	var removedPlayer *playerClient
	for id, pc := range h.players {
		if pc.conn == conn {
			delete(h.players, id)
			removedPlayerID = id
			removedPlayer = pc
			break
		}
	}
	h.mu.Unlock()

	if removedPlayer != nil {
		removedPlayer.close()
		h.store.SetOffline(removedPlayerID)
	}
	if removedPending || removedPlayer != nil {
		h.BroadcastAdminState()
	}
}

// DisconnectPlayer forcibly disconnects an active TV socket (e.g. on TV deletion).
func (h *Hub) DisconnectPlayer(tvID string) {
	h.mu.Lock()
	cur := h.players[tvID]
	if cur != nil {
		delete(h.players, tvID)
	}
	h.mu.Unlock()
	if cur != nil {
		cur.close()
	}
}

// RegisterPlayer attaches a TV player WebSocket connection, replacing any stale socket for that ID.
func (h *Hub) RegisterPlayer(tvID string, conn *ws.Conn) {
	pc := newPlayerClient(tvID, conn)

	h.mu.Lock()
	old := h.players[tvID]
	h.players[tvID] = pc
	h.mu.Unlock()

	if old != nil && old.conn != conn {
		old.close()
	}
	h.BroadcastAdminState()
}

// UnregisterPlayer detaches a TV player WebSocket if it is still the active connection.
func (h *Hub) UnregisterPlayer(tvID string, conn *ws.Conn) {
	h.mu.Lock()
	cur := h.players[tvID]
	removed := false
	if cur != nil && cur.conn == conn {
		delete(h.players, tvID)
		removed = true
	}
	h.mu.Unlock()

	if removed {
		cur.close()
		h.store.SetOffline(tvID)
		h.BroadcastAdminState()
	}
}

// RegisterAdmin adds a portal WebSocket client scoped to userID ("" for CLI admin override).
func (h *Hub) RegisterAdmin(userID string, conn *ws.Conn) {
	ac := newAdminClient(userID, conn, func(c *ws.Conn) {
		h.UnregisterAdmin(c)
	})
	h.mu.Lock()
	h.admins[conn] = ac
	h.mu.Unlock()
	if raw, err := json.Marshal(h.buildSnapshotFor(userID)); err == nil {
		ac.enqueue(raw)
	}
}

// UnregisterAdmin removes a portal WebSocket client.
func (h *Hub) UnregisterAdmin(conn *ws.Conn) {
	h.mu.Lock()
	ac := h.admins[conn]
	delete(h.admins, conn)
	h.mu.Unlock()
	if ac != nil {
		ac.close()
	}
}

// KickUserSessions disconnects active WebSocket sessions belonging to userID.
func (h *Hub) KickUserSessions(userID string) {
	h.mu.Lock()
	var toClose []*adminClient
	for conn, ac := range h.admins {
		if ac.userID == userID {
			delete(h.admins, conn)
			toClose = append(toClose, ac)
		}
	}
	h.mu.Unlock()
	for _, ac := range toClose {
		ac.close()
	}
}

// SyncTV pushes the effective PlaySpec and media list to a single connected TV player.
func (h *Hub) SyncTV(tvID string) bool {
	h.mu.RLock()
	pc := h.players[tvID]
	h.mu.RUnlock()
	if pc == nil {
		return false
	}

	spec, items := h.store.EffectivePlaySpec(tvID)
	tvName := ""
	if tv, ok := h.store.GetTV(tvID); ok {
		tvName = tv.Name
	}
	msg := ServerMessage{
		Type:   "sync",
		Spec:   &spec,
		Items:  items,
		TVName: tvName,
	}
	return pc.conn.WriteJSON(msg) == nil
}

// SyncAllTVs pushes updated effective playback specs to every connected TV player.
func (h *Hub) SyncAllTVs() {
	h.mu.RLock()
	ids := make([]string, 0, len(h.players))
	for id := range h.players {
		ids = append(ids, id)
	}
	h.mu.RUnlock()

	for _, id := range ids {
		h.SyncTV(id)
	}
	h.BroadcastAdminState()
}

// SendCommand sends a direct control command to a connected TV player.
func (h *Hub) SendCommand(tvID, action string, value any) bool {
	h.mu.RLock()
	pc := h.players[tvID]
	h.mu.RUnlock()
	if pc == nil {
		return false
	}
	return pc.conn.WriteJSON(ServerMessage{
		Type:   "command",
		Action: action,
		Value:  value,
	}) == nil
}

// StartCast begins (or updates targets for) a live device screen cast to selected TVs.
func (h *Hub) StartCast(castID, label string, targetIDs []string) []string {
	if label == "" {
		label = "Device Screen"
	}

	targets := make(map[string]bool)
	for _, id := range targetIDs {
		if id != "" {
			targets[id] = true
		}
	}

	h.mu.Lock()
	prev := h.casts[castID]
	var removedTargets []string
	if prev != nil {
		for oldID := range prev.targets {
			if !targets[oldID] {
				removedTargets = append(removedTargets, oldID)
			}
		}
	}
	h.casts[castID] = &castSession{
		id:      castID,
		label:   label,
		targets: targets,
	}

	activeTargets := make([]*playerClient, 0, len(targets))
	startedIDs := make([]string, 0, len(targets))
	for id := range targets {
		if pc := h.players[id]; pc != nil {
			activeTargets = append(activeTargets, pc)
			startedIDs = append(startedIDs, id)
		}
	}
	stopTargets := make([]*playerClient, 0, len(removedTargets))
	for _, id := range removedTargets {
		if pc := h.players[id]; pc != nil {
			stopTargets = append(stopTargets, pc)
		}
	}
	h.mu.Unlock()

	for _, pc := range stopTargets {
		_ = pc.conn.WriteJSON(ServerMessage{Type: "cast_stop", CastID: castID})
	}
	for _, pc := range activeTargets {
		_ = pc.conn.WriteJSON(ServerMessage{Type: "cast_start", CastID: castID, Label: label})
		h.store.UpdateTVStatus(pc.id, store.PlaybackStatus{
			State:        "casting",
			CurrentTitle: "Live Cast: " + label,
			Mode:         "cast",
			UpdatedAt:    time.Now().UnixMilli(),
		})
	}
	h.BroadcastAdminState()
	return startedIDs
}

// RelayCastFrame forwards a binary screen frame to all active target TVs for castID.
func (h *Hub) RelayCastFrame(castID string, frame []byte) {
	h.mu.RLock()
	sess := h.casts[castID]
	if sess == nil {
		h.mu.RUnlock()
		return
	}
	clients := make([]*playerClient, 0, len(sess.targets))
	for id := range sess.targets {
		if pc := h.players[id]; pc != nil {
			clients = append(clients, pc)
		}
	}
	h.mu.RUnlock()

	for _, pc := range clients {
		pc.enqueueFrame(frame)
	}
}

// StopCast ends a device screen cast and instructs target TVs to resume their playlist.
func (h *Hub) StopCast(castID string) {
	h.mu.Lock()
	sess := h.casts[castID]
	if sess == nil {
		h.mu.Unlock()
		return
	}
	delete(h.casts, castID)
	clients := make([]*playerClient, 0, len(sess.targets))
	for id := range sess.targets {
		if pc := h.players[id]; pc != nil {
			clients = append(clients, pc)
		}
	}
	h.mu.Unlock()

	for _, pc := range clients {
		_ = pc.conn.WriteJSON(ServerMessage{Type: "cast_stop", CastID: castID})
		h.SyncTV(pc.id)
	}
	h.BroadcastAdminState()
}

// IsCasting reports whether a live screen cast is showing on a TV.
func (h *Hub) IsCasting(tvID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, sess := range h.casts {
		if sess.targets[tvID] {
			return true
		}
	}
	return false
}

// StopCastForTV removes a single TV from any active cast (e.g. when admin overrides/reverts).
func (h *Hub) StopCastForTV(tvID string) {
	h.mu.Lock()
	var castIDs []string
	for cid, sess := range h.casts {
		if sess.targets[tvID] {
			delete(sess.targets, tvID)
			castIDs = append(castIDs, cid)
		}
	}
	pc := h.players[tvID]
	h.mu.Unlock()

	if pc != nil && len(castIDs) > 0 {
		for _, cid := range castIDs {
			_ = pc.conn.WriteJSON(ServerMessage{Type: "cast_stop", CastID: cid})
		}
	}
}

// BroadcastAdminState pushes role-filtered state snapshots to all open portal WebSocket clients.
func (h *Hub) BroadcastAdminState() {
	h.mu.RLock()
	clients := make([]*adminClient, 0, len(h.admins))
	for _, ac := range h.admins {
		clients = append(clients, ac)
	}
	h.mu.RUnlock()

	if len(clients) == 0 {
		return
	}
	cache := make(map[string][]byte)
	for _, ac := range clients {
		raw, ok := cache[ac.userID]
		if !ok {
			var err error
			raw, err = json.Marshal(h.buildSnapshotFor(ac.userID))
			if err != nil {
				continue
			}
			cache[ac.userID] = raw
		}
		ac.enqueue(raw)
	}
}

func (h *Hub) buildSnapshotFor(userID string) map[string]any {
	if userID == "" {
		return map[string]any{
			"type":           "state",
			"tvs":            h.store.ListTVs(),
			"pendingTvs":     h.ListPending(),
			"media":          h.store.ListMedia(),
			"defaultContent": h.store.GetDefaultContent(),
			"users":          h.store.ListUsers(),
			"schedules":      h.store.ListSchedules(),
		}
	}
	u, ok := h.store.GetUser(userID)
	if !ok {
		return map[string]any{"type": "state", "tvs": []*store.TV{}}
	}
	switch u.Role {
	case store.RoleAdmin:
		return map[string]any{
			"type":           "state",
			"tvs":            h.store.ListTVs(),
			"pendingTvs":     h.ListPending(),
			"media":          h.store.ListMedia(),
			"defaultContent": h.store.GetDefaultContent(),
			"users":          h.store.ListUsers(),
			"schedules":      h.store.ListSchedules(),
		}
	case store.RoleManager:
		return map[string]any{
			"type":           "state",
			"tvs":            h.store.FilterTVsForUser(u),
			"media":          h.store.ListMedia(),
			"defaultContent": h.store.GetDefaultContent(),
		}
	default: // RoleCast
		return map[string]any{
			"type": "state",
			"tvs":  h.store.FilterTVsForUser(u),
		}
	}
}

func newTempID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "pend-" + hex.EncodeToString(b[:])
}

func newPairingCode() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	n := binary.BigEndian.Uint32(b[:]) % 1_000_000
	return fmt.Sprintf("%03d-%03d", n/1000, n%1000)
}
