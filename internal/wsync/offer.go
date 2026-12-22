package wsync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// A client tells its hub which workspaces it has, so the hub can list the
// ones it lacks as placeholders (docs/SYNC.md 占位与懒同步):
//   POST <base>/v1/admin/sync/offers  OffersReq -> OffersReply
// Only metadata travels; Want names the offered workspaces the hub has put
// to use, which the client then syncs without a manual `sync on`

// Offer is one workspace a client lets the hub map
type Offer struct {
	Name   string `json:"name"`
	Remote string `json:"remote,omitempty"` // origin fetch url, usable from another machine
	Web    string `json:"web,omitempty"`    // https form for GitHub remotes
	Branch string `json:"branch,omitempty"`
	Head   string `json:"head,omitempty"` // commit checked out on the client
	Git    bool   `json:"git,omitempty"`
}

type OffersReq struct {
	Node   string  `json:"node"`
	Offers []Offer `json:"offers"`
}

type OffersReply struct {
	OK    bool     `json:"ok"`
	Now   int64    `json:"now"`
	Want  []string `json:"want"`
	Error string   `json:"error,omitempty"`
}

// Placeholder is an offered workspace the hub has no workspace for yet
type Placeholder struct {
	Offer
	From string    `json:"from"` // client node id
	Seen time.Time `json:"seen"`
}

// OfferEvery is how often a client reports its workspaces
const OfferEvery = 30 * time.Second

// OfferTTL drops a client's offers it stopped reporting
const OfferTTL = 24 * time.Hour

// PostOffers reports a client's workspaces to its hub
func PostOffers(ctx context.Context, base, token string, req OffersReq) (OffersReply, error) {
	var rep OffersReply
	raw, err := json.Marshal(req)
	if err != nil {
		return rep, err
	}
	hr, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(base, "/")+"/v1/admin/sync/offers", bytes.NewReader(raw))
	if err != nil {
		return rep, err
	}
	hr.Header.Set("Authorization", "Bearer "+token)
	hr.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(hr)
	if err != nil {
		return rep, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		return rep, fmt.Errorf("VPS 回应 HTTP %d, 不是上报接口的 JSON (VPS 的 hxoad 可能还没升级)", resp.StatusCode)
	}
	if !rep.OK && rep.Error != "" {
		return rep, fmt.Errorf("%s", rep.Error)
	}
	return rep, nil
}
