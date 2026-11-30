package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/feed"
	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// maxWindowYears is the longest span of transactions one request may ask for. The
// feed cache and the balance reconstruction do not bound a request themselves.
const maxWindowYears = 6

// Holders are the configured account holders, each with its own client and feed cache.
type Holders struct {
	cfg    config.Starling
	byName map[string]*Holder
	names  []string
	// now is the clock the tools read "today" from: time.Now, or a fixed time in tests.
	now func() time.Time
}

// Holder is one account holder: a client, a feed cache and lazily loaded details.
type Holder struct {
	Name   string
	cfg    config.Starling
	all    *Holders
	client *starling.Client
	cache  *feed.Cache

	mu      sync.Mutex
	info    *holderInfo
	idents  []config.AccountMatch
	identAt time.Time
	identOK bool
}

// holderInfo is what is loaded once per cache lifetime for a holder.
type holderInfo struct {
	holder   starling.AccountHolder
	name     string
	accounts []starling.Account
	spaces   map[string][]starling.Space // by account UID
	// spacesErr says why an account's spaces could not be read; the other
	// accounts still work, and Spaces returns the error for that account.
	spacesErr map[string]error
	at        time.Time
}

// NewHolders creates the holders from the configured tokens.
func NewHolders(cfg config.Starling) *Holders {
	h := &Holders{cfg: cfg, byName: map[string]*Holder{}, now: time.Now}
	for _, ch := range cfg.Holders {
		h.byName[ch.Name] = &Holder{Name: ch.Name, cfg: cfg, all: h, client: starling.New(ch, cfg), cache: feed.New(cfg.CacheTTL, 0)}
		h.names = append(h.names, ch.Name)
	}
	return h
}

// SetClock replaces the clock the tools read the current time from (time.Now by
// default), so tests can pin "today" to their data.
func (h *Holders) SetClock(now func() time.Time) { h.now = now }

// Now is the current time by the holders' clock.
func (h *Holders) Now() time.Time { return h.now() }

// Names lists the configured holder names.
func (h *Holders) Names() []string { return append([]string(nil), h.names...) }

// Get returns a holder by name; "" means "default".
func (h *Holders) Get(name string) (*Holder, error) {
	if name == "" {
		name = "default"
	}
	if x, ok := h.byName[name]; ok {
		return x, nil
	}
	return nil, fmt.Errorf("unknown holder %q: configured holders are %s", name, strings.Join(h.names, ", "))
}

// Redact removes every holder's access token from s.
func (h *Holders) Redact(s string) string {
	for _, x := range h.byName {
		s = x.client.Redact(s)
	}
	return s
}

// ShowIdentifiers reports whether sort codes, account numbers and the like are shown in full.
func (h *Holders) ShowIdentifiers() bool { return h.cfg.ShowIdentifiers }

func (x *Holder) ttl() time.Duration { return x.cfg.CacheTTL }

// load returns the holder's details, fetching them when missing or older than the cache TTL.
func (x *Holder) load(ctx context.Context) (*holderInfo, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.info != nil && time.Since(x.info.at) < x.ttl() {
		return x.info, nil
	}
	info := &holderInfo{spaces: map[string][]starling.Space{}, spacesErr: map[string]error{}}
	var err error
	if info.holder, err = x.client.AccountHolder(ctx); err != nil {
		return nil, err
	}
	if info.name, err = x.client.HolderName(ctx); err != nil {
		return nil, err
	}
	if info.accounts, err = x.client.Accounts(ctx); err != nil {
		return nil, err
	}
	for _, a := range info.accounts {
		if info.spaces[a.UID], err = x.client.Spaces(ctx, a.UID); err != nil {
			info.spacesErr[a.UID] = err
		}
	}
	info.at = time.Now()
	if len(info.spacesErr) == 0 { // a failure is retried on the next call, not cached
		x.info = info
	}
	return info, nil
}

// Client is the holder's API client.
func (x *Holder) Client() *starling.Client { return x.client }

// Details returns the holder's account holder record and name.
func (x *Holder) Details(ctx context.Context) (starling.AccountHolder, string, error) {
	info, err := x.load(ctx)
	if err != nil {
		return starling.AccountHolder{}, "", err
	}
	return info.holder, info.name, nil
}

// Accounts lists the holder's accounts.
func (x *Holder) Accounts(ctx context.Context) ([]starling.Account, error) {
	info, err := x.load(ctx)
	if err != nil {
		return nil, err
	}
	return append([]starling.Account(nil), info.accounts...), nil
}

// Spaces lists an account's savings goals and spending spaces.
func (x *Holder) Spaces(ctx context.Context, accountUID string) ([]starling.Space, error) {
	info, err := x.load(ctx)
	if err != nil {
		return nil, err
	}
	if err := info.spacesErr[accountUID]; err != nil {
		return nil, err
	}
	return append([]starling.Space(nil), info.spaces[accountUID]...), nil
}

// Select returns the account named by ref (a UID or a name, case-insensitive),
// or all the holder's accounts when ref is empty.
func (x *Holder) Select(ctx context.Context, ref string) ([]starling.Account, error) {
	accts, err := x.Accounts(ctx)
	if err != nil || ref == "" {
		return accts, err
	}
	for _, a := range accts {
		if a.UID == ref {
			return []starling.Account{a}, nil
		}
	}
	var names []string
	var found []starling.Account
	for _, a := range accts {
		names = append(names, a.Name)
		if strings.EqualFold(a.Name, ref) {
			found = append(found, a)
		}
	}
	switch len(found) {
	case 1:
		return found, nil
	case 0:
		return nil, fmt.Errorf("no account %q for holder %q: accounts are %s", ref, x.Name, strings.Join(names, ", "))
	}
	return nil, fmt.Errorf("account name %q is ambiguous for holder %q: use its UID", ref, x.Name)
}

// matchesOf returns this holder's account identifiers as matchers, cached.
func (x *Holder) matchesOf(ctx context.Context) ([]config.AccountMatch, error) {
	accts, err := x.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	x.mu.Lock()
	if x.identOK && time.Since(x.identAt) < x.ttl() {
		out := x.idents
		x.mu.Unlock()
		return out, nil
	}
	x.mu.Unlock()
	var out []config.AccountMatch
	for _, a := range accts {
		id, err := x.client.Identifiers(ctx, a.UID)
		if err != nil {
			return nil, err
		}
		if id.SortCode != "" && id.AccountNumber != "" {
			out = append(out, config.AccountMatch{SortCode: id.SortCode, AccountNumber: id.AccountNumber})
		}
	}
	x.mu.Lock()
	x.idents, x.identAt, x.identOK = out, time.Now(), true
	x.mu.Unlock()
	return out, nil
}

// Rules builds the classifier's rules for this holder. Every other configured
// holder is listed with its name, type and account identifiers (one extra, cached
// call each) so pay between a personal and a business holder is recognised. A
// holder that cannot be read is left out, with a warning, rather than failing
// the request.
func (x *Holder) Rules(ctx context.Context) (ledger.Rules, []string, error) {
	info, err := x.load(ctx)
	if err != nil {
		return ledger.Rules{}, nil, err
	}
	var warnings []string
	r := ledger.Rules{
		HolderType: info.holder.Type, HolderName: info.name,
		OwnAccounts: x.cfg.OwnAccounts, CompanyAccounts: x.cfg.CompanyAccounts,
		Spaces: map[string]string{}, OwnAccountUIDs: map[string]bool{},
	}
	for _, a := range info.accounts {
		r.OwnAccountUIDs[a.UID] = true
		for _, sp := range info.spaces[a.UID] {
			r.Spaces[sp.Category] = sp.Name
		}
	}
	for _, name := range x.all.names {
		if name == x.Name {
			continue
		}
		o := x.all.byName[name]
		oi, err := o.load(ctx)
		if err == nil {
			var ms []config.AccountMatch
			if ms, err = o.matchesOf(ctx); err == nil {
				r.OtherHolders = append(r.OtherHolders, ledger.OtherHolder{Name: oi.name, Type: oi.holder.Type, Matches: ms})
			}
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("owner-pay classification may be incomplete: holder %q could not be read (%s)", name, x.all.Redact(err.Error())))
		}
	}
	return r, warnings, nil
}

// Txns returns the classified transactions in [from, to) of one account (a UID
// or name) or of all the holder's accounts when account is empty. Each account's
// main feed and its spending spaces' feeds are included. A window longer than
// six years is refused. The warnings say what could not be taken into account,
// such as another holder that could not be read; tools include them in results.
func (x *Holder) Txns(ctx context.Context, account string, from, to time.Time) ([]ledger.Txn, []string, error) {
	if to.After(from.AddDate(maxWindowYears, 0, 0)) {
		return nil, nil, fmt.Errorf("the period is too long: ask for at most 6 years at a time")
	}
	accts, err := x.Select(ctx, account)
	if err != nil {
		return nil, nil, err
	}
	rules, warnings, err := x.Rules(ctx)
	if err != nil {
		return nil, nil, err
	}
	var out []ledger.Txn
	for _, a := range accts {
		cats := []string{a.DefaultCategory}
		spaces, err := x.Spaces(ctx, a.UID)
		if err != nil {
			return nil, nil, err
		}
		for _, sp := range spaces {
			if sp.Kind == "spending" {
				cats = append(cats, sp.Category)
			}
		}
		for _, cat := range cats {
			items, err := x.cache.Items(ctx, x.client, a.UID, cat, from, to)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, ledger.Classify(items, ledger.Account{UID: a.UID, Name: a.Name}, rules)...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].TransactionTime.Equal(out[j].TransactionTime) {
			return out[i].TransactionTime.Before(out[j].TransactionTime)
		}
		return out[i].UID < out[j].UID
	})
	return out, warnings, nil
}

// writeScope reports whether an access token scope can change something.
func writeScope(s string) bool {
	for _, suffix := range []string{":create", ":write", ":edit", ":delete"} {
		if strings.HasSuffix(s, suffix) {
			return true
		}
	}
	for _, prefix := range []string{"pay-local", "savings-goal-transfer"} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func scopeWarning(holder string, scopes []string) string {
	var w []string
	for _, s := range scopes {
		if writeScope(s) {
			w = append(w, s)
		}
	}
	if len(w) == 0 {
		return ""
	}
	return fmt.Sprintf("holder %q's token can %s. starling-mcp never uses these, but a read-only token is safer: see docs/getting-started.md.", holder, strings.Join(w, ", "))
}

// CheckScopes returns a warning for every holder whose token can do more than
// read, and for every token that could not be checked. It never fails.
func (h *Holders) CheckScopes(ctx context.Context) []string {
	res := make([]string, len(h.names))
	var wg sync.WaitGroup
	for i, name := range h.names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := h.byName[name].client.Identity(ctx)
			if err != nil {
				res[i] = fmt.Sprintf("holder %q: could not check the token's scopes: %s", name, h.Redact(err.Error()))
				return
			}
			res[i] = scopeWarning(name, id.Scopes)
		}()
	}
	wg.Wait()
	var out []string
	for _, w := range res {
		if w != "" {
			out = append(out, w)
		}
	}
	return out
}

// HolderArgs selects a holder and an account for the tools that need them.
type HolderArgs struct {
	Holder  string `json:"holder,omitempty" jsonschema:"Which configured account holder (default: default)"`
	Account string `json:"account,omitempty" jsonschema:"Account name or UID (default: all of the holder's accounts)"`
}

// HolderOnly selects a holder for the tools that are not about one account.
type HolderOnly struct {
	Holder string `json:"holder,omitempty" jsonschema:"Which configured account holder (default: default)"`
}
