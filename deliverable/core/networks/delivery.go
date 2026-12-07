package networks

// LocalDeliveryStatus is what a local device network's own protocol proves about a sent message
// (networks.md "Delivery and read on local device networks").
type LocalDeliveryStatus struct {
	// Delivered: the device acknowledged that it has the content.
	Delivered Capability `json:"delivered"`
	// Seen: a person on the device acknowledged it.
	Seen Capability `json:"seen"`
}

// LocalDelivery holds the delivered and seen rows of the local device networks, which have no
// server to confirm a send.
var LocalDelivery = map[string]LocalDeliveryStatus{
	"localsend": {
		Delivered: Yes("each upload answered with 200; text that rode with files by the offer's preview"),
		Seen: Yes("a lone text message, which LocalSend answers only after a person taps Close, Copy or Open, " +
			"and files to a mux receiver, whose X-Mux-Acknowledged header states its user's tap; " +
			"not files to stock LocalSend, which Quick Save may accept without a person"),
	},
	"kdeconnect": {
		Delivered: Yes("files only: the device fetched the whole payload and closed the connection; " +
			"text and pings have no acknowledgement and stay Sent"),
		Seen: No("the share and ping plugins send nothing back when the computer shows or saves a share"),
	},
	"bonjour": {
		Delivered: Yes("XEP-0184 delivery receipts, when the peer's client sends them"),
		Seen:      Yes("XEP-0333 displayed markers, when the peer's client sends them"),
	},
	"bitchat": {
		Delivered: Yes("Bitchat delivery receipts for private messages"),
		Seen:      Yes("Bitchat read receipts, unless the peer suppresses them"),
	},
	"quickshare": {
		Delivered: No("mux never sends over Quick Share"),
		Seen:      No("mux never sends over Quick Share"),
	},
}
