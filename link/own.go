package link

// What an app of the company's own has said to it in Own.State by the app it asked to call.
const (
	Asked = "asked"
	In    = "in"
	Out   = "out"
)

// Own is an app of the company's own that asked to call the one tool this app opens to such apps
// (llocal.json's own_apps): GET /own answers a list of them. Anyone names an app as they like, so
// it is known by ID, which never changes, and shown with Address.
type Own struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	State   string `json:"state"`
}

// OwnCall is the body of POST /own/call: the arguments of the one tool that the app at To, an
// address like https://chat.acme.llocal.app, opens to its company's own apps. The first asks to
// be let in. The answer is an Answer.
type OwnCall struct {
	To    string         `json:"to"`
	Args  map[string]any `json:"args"`
	Cause string         `json:"cause,omitempty"`
}

// Let is the body of POST /own/let: whether the app whose llocal id is App may call the tool.
// A yes carries For, the identity token of the person who says so.
type Let struct {
	App string `json:"app"`
	In  bool   `json:"in"`
	For string `json:"for,omitempty"`
}

// Back is the body of POST /own/back: a POST to the app whose llocal id is App, which was let
// in, at Path, which its llocal.json's called_back covers. Headers are ones that start with X-.
// The answer is a Backed.
type Back struct {
	App     string            `json:"app"`
	Path    string            `json:"path"`
	Type    string            `json:"type"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body"`
	Cause   string            `json:"cause,omitempty"`
}

// Backed is what the app called back answered: its words, so data.
type Backed struct {
	Status int    `json:"status"`
	Type   string `json:"type"`
	Body   string `json:"body"`
}
