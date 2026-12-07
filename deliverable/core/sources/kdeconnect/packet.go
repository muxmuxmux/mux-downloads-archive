package kdeconnect

import (
	"encoding/json"
	"errors"
	"time"
)

// Packet types most handles (kdeconnect.md "Capabilities").
const (
	TypeIdentity           = "kdeconnect.identity"
	TypePair               = "kdeconnect.pair"
	TypePing               = "kdeconnect.ping"
	TypeShare              = "kdeconnect.share.request"
	TypeShareUpdate        = "kdeconnect.share.request.update"
	TypeNotification       = "kdeconnect.notification"
	maxIdentityPacket      = 8192
	maxPacket              = 1 << 20
	udpPort                = 1716
	minTCPPort, maxTCPPort = 1716, 1764
	minPayloadPort         = 1739
	maxPayloadPort         = 1764
)

// IncomingCapabilities and OutgoingCapabilities are the packet types most takes and sends.
var (
	IncomingCapabilities = []string{TypeShare, TypeShareUpdate, TypePing, TypeNotification}
	OutgoingCapabilities = []string{TypeShare, TypePing}
)

// Packet is one KDE Connect network packet.
type Packet struct {
	ID                  int64           `json:"id"`
	Type                string          `json:"type"`
	Body                json.RawMessage `json:"body"`
	PayloadSize         int64           `json:"payloadSize,omitempty"`
	PayloadTransferInfo *TransferInfo   `json:"payloadTransferInfo,omitempty"`
}

// TransferInfo names the port a payload is served on.
type TransferInfo struct {
	Port int `json:"port"`
}

// NewPacket builds a packet with the current time as its ID.
func NewPacket(typ string, body any) *Packet {
	raw, _ := json.Marshal(body)
	if body == nil {
		raw = []byte("{}")
	}
	return &Packet{ID: time.Now().UnixMilli(), Type: typ, Body: raw}
}

// Encode is the packet as one line.
func (p *Packet) Encode() []byte {
	raw, _ := json.Marshal(p)
	return append(raw, '\n')
}

// Decode reads the body into v.
func (p *Packet) Decode(v any) error {
	if len(p.Body) == 0 {
		return nil
	}
	return json.Unmarshal(p.Body, v)
}

// ParsePacket parses one line.
func ParsePacket(line []byte) (*Packet, error) {
	p := &Packet{}
	if err := json.Unmarshal(line, p); err != nil {
		return nil, err
	}
	if p.Type == "" {
		return nil, errors.New("kdeconnect: packet without type")
	}
	return p, nil
}

// IdentityBody is the body of an identity packet: an announcement, a connection packet or the
// full identity after the TLS handshake.
type IdentityBody struct {
	DeviceID              string   `json:"deviceId"`
	DeviceName            string   `json:"deviceName"`
	DeviceType            string   `json:"deviceType,omitempty"`
	ProtocolVersion       int      `json:"protocolVersion"`
	IncomingCapabilities  []string `json:"incomingCapabilities,omitempty"`
	OutgoingCapabilities  []string `json:"outgoingCapabilities,omitempty"`
	TCPPort               int      `json:"tcpPort,omitempty"`
	TargetDeviceID        string   `json:"targetDeviceId,omitempty"`
	TargetProtocolVersion int      `json:"targetProtocolVersion,omitempty"`
}

// PairBody is a pairing packet's body: a timestamp marks a request.
type PairBody struct {
	Pair      bool   `json:"pair"`
	Timestamp *int64 `json:"timestamp,omitempty"`
}

// ShareBody is a share packet's body: a file (with a payload), a text or a URL.
type ShareBody struct {
	Filename     string `json:"filename,omitempty"`
	CreationTime int64  `json:"creationTime,omitempty"`
	LastModified int64  `json:"lastModified,omitempty"`
	Open         bool   `json:"open,omitempty"`
	Text         string `json:"text,omitempty"`
	URL          string `json:"url,omitempty"`
}

// PingBody is a ping's optional message.
type PingBody struct {
	Message string `json:"message,omitempty"`
}

// NotificationBody is a computer's notification (its Send notifications plugin).
type NotificationBody struct {
	ID          string `json:"id"`
	AppName     string `json:"appName"`
	Ticker      string `json:"ticker"`
	Title       string `json:"title"`
	Text        string `json:"text"`
	IsClearable bool   `json:"isClearable"`
	Silent      bool   `json:"silent"`
	IsCancel    bool   `json:"isCancel"`
}
