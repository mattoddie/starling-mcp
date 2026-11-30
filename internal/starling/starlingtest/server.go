// Package starlingtest is a mock of the parts of the Starling API the server reads,
// serving synthetic fixtures in the real API's JSON shapes.
package starlingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/starling"
)

// Fixture is the data a Server serves. Map keys are noted per field.
type Fixture struct {
	Holder          starling.AccountHolder
	Name            string
	Scopes          []string
	Accounts        []starling.Account
	Balances        map[string]starling.Balance          // accountUID
	Identifiers     map[string]starling.Identifiers      // accountUID
	Spaces          map[string][]starling.Space          // accountUID
	Feed            map[string][]starling.FeedItem       // accountUID/categoryUID
	Mastercard      map[string]map[string]any            // feed item UID
	Attachments     map[string][]map[string]any          // feed item UID
	Export          string                               // CSV body
	Mandates        []starling.Mandate                   // filtered by AccountUID
	MandatePayments map[string][]starling.MandatePayment // mandateUID
	StandingOrders  map[string][]starling.StandingOrder  // accountUID/categoryUID
	Upcoming        map[string][]time.Time               // orderUID
	Payees          []starling.Payee
	PayeePayments   map[string][]starling.FeedItem         // payeeUID/payeeAccountUID
	Scheduled       map[string][]starling.ScheduledPayment // payeeUID (served for each of the payee's accounts)
	Cards           []starling.Card
}

// payeeAccount reports whether accountUID is one of the payee's accounts.
func (f Fixture) payeeAccount(payeeUID, accountUID string) bool {
	for _, p := range f.Payees {
		if p.UID != payeeUID {
			continue
		}
		for _, a := range p.Accounts {
			if a.UID == accountUID {
				return true
			}
		}
	}
	return false
}

// Server is an httptest.Server serving a Fixture. Use its URL as STARLING_API_URL.
type Server struct {
	*httptest.Server
	f    Fixture
	mu   sync.Mutex
	reqs []string
}

// New starts a mock API that is closed when the test ends.
func New(t *testing.T, f Fixture) *Server {
	t.Helper()
	s := &Server{f: f}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

// Requests returns the method, path and query of every request received, in order.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]any{"success": false, "errors": []map[string]string{{"message": msg}}})
}

func day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02")
}

func stamp(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.reqs = append(s.reqs, r.Method+" "+r.URL.RequestURI())
	s.mu.Unlock()
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "read-only mock")
		return
	}
	p, ok := strings.CutPrefix(r.URL.Path, "/api/v2/")
	if !ok {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	seg := strings.Split(p, "/")
	q := r.URL.Query()
	f := s.f
	switch {
	case p == "identity/token":
		reply(w, 200, map[string]any{"accountHolderUid": f.Holder.UID, "scopes": f.Scopes, "expiresInSeconds": 3600, "authenticated": true})
	case p == "account-holder":
		reply(w, 200, map[string]any{"accountHolderUid": f.Holder.UID, "accountHolderType": f.Holder.Type})
	case p == "account-holder/name":
		reply(w, 200, map[string]any{"accountHolderName": f.Name})
	case p == "accounts":
		var accs []map[string]any
		for _, a := range f.Accounts {
			accs = append(accs, map[string]any{"accountUid": a.UID, "name": a.Name, "accountType": a.Type,
				"currency": a.Currency, "defaultCategory": a.DefaultCategory, "createdAt": stamp(a.CreatedAt)})
		}
		reply(w, 200, map[string]any{"accounts": accs})
	case len(seg) == 3 && seg[0] == "accounts" && seg[2] == "balance":
		b, ok := f.Balances[seg[1]]
		if !ok {
			fail(w, 404, "no such account")
			return
		}
		reply(w, 200, map[string]any{"clearedBalance": b.Cleared, "effectiveBalance": b.Effective,
			"pendingTransactions": b.PendingTransactions, "totalClearedBalance": b.TotalCleared, "totalEffectiveBalance": b.TotalEffective})
	case len(seg) == 3 && seg[0] == "accounts" && seg[2] == "identifiers":
		i, ok := f.Identifiers[seg[1]]
		if !ok {
			fail(w, 404, "no such account")
			return
		}
		reply(w, 200, map[string]any{"accountIdentifier": i.AccountNumber, "bankIdentifier": i.SortCode, "iban": i.IBAN, "bic": i.BIC})
	case len(seg) == 3 && seg[0] == "accounts" && seg[2] == "feed-export":
		if q.Get("start") == "" {
			fail(w, 400, "start is required")
			return
		}
		w.Header().Set("Content-Type", "text/csv")
		w.Write([]byte(f.Export))
	case len(seg) == 3 && seg[0] == "account" && seg[2] == "spaces":
		s.spaces(w, seg[1])
	case seg[0] == "feed":
		s.feed(w, q, seg)
	case len(seg) == 4 && seg[0] == "direct-debit" && seg[1] == "mandates" && seg[2] == "account":
		var ms []map[string]any
		for _, m := range f.Mandates {
			if m.AccountUID != seg[3] {
				continue
			}
			e := map[string]any{"uid": m.UID, "reference": m.Reference, "status": m.Status, "created": stamp(m.Created),
				"cancelled": stamp(m.Cancelled), "originatorName": m.Originator, "accountUid": m.AccountUID, "categoryUid": m.CategoryUID}
			if m.LastPayment != nil {
				e["lastPayment"] = map[string]any{"lastDate": day(m.LastPayment.Date), "lastAmount": m.LastPayment.Amount}
			}
			ms = append(ms, e)
		}
		reply(w, 200, map[string]any{"mandates": ms})
	case len(seg) == 4 && seg[0] == "direct-debit" && seg[3] == "payments":
		since, ok := parseDay(q.Get("since"))
		if !ok {
			fail(w, 400, "since must be a date")
			return
		}
		var ps []map[string]any
		for _, m := range f.MandatePayments[seg[2]] {
			if !m.Date.Before(since) {
				ps = append(ps, map[string]any{"paymentAmount": m.Amount, "createdAt": stamp(m.Date)})
			}
		}
		reply(w, 200, map[string]any{"directDebitPayments": ps})
	case seg[0] == "payments" && len(seg) >= 7 && seg[1] == "local" && seg[6] == "standing-orders":
		s.standingOrders(w, q, seg)
	case p == "payees":
		var ps []map[string]any
		for _, e := range f.Payees {
			var accs []map[string]any
			for _, a := range e.Accounts {
				accs = append(accs, map[string]any{"payeeAccountUid": a.UID, "description": a.Description,
					"bankIdentifier": a.SortCode, "accountIdentifier": a.AccountNumber, "bankIdentifierType": "SORT_CODE"})
			}
			ps = append(ps, map[string]any{"payeeUid": e.UID, "payeeName": e.Name, "payeeType": e.Type, "accounts": accs})
		}
		reply(w, 200, map[string]any{"payees": ps})
	case len(seg) == 5 && seg[0] == "payees" && seg[2] == "account" && (seg[4] == "payments" || seg[4] == "scheduled-payments") && !f.payeeAccount(seg[1], seg[3]):
		// Like the real API: the account in the path must be one of the payee's
		// (payeeAccountUid from the payees list), not the holder's.
		reply(w, 403, map[string]any{"error": "UNAUTHORISED", "error_description": "Unauthorised API Access: requested access to PayeeAccountUid " + seg[3]})
	case len(seg) == 5 && seg[0] == "payees" && seg[2] == "account" && seg[4] == "payments":
		since, ok := parseDay(q.Get("since"))
		if !ok {
			fail(w, 400, "since must be a date")
			return
		}
		var ps []map[string]any
		for _, it := range f.PayeePayments[seg[1]+"/"+seg[3]] {
			if !it.TransactionTime.Before(since) {
				ps = append(ps, map[string]any{"paymentUid": it.UID, "paymentAmount": it.Amount,
					"reference": it.Reference, "createdAt": stamp(it.TransactionTime), "spendingCategory": it.SpendingCategory})
			}
		}
		reply(w, 200, map[string]any{"payments": ps})
	case len(seg) == 5 && seg[0] == "payees" && seg[2] == "account" && seg[4] == "scheduled-payments":
		var ps []map[string]any
		for _, sp := range f.Scheduled[seg[1]] {
			e := map[string]any{"payeeUid": sp.PayeeUID, "categoryUid": sp.CategoryUID, "recipientName": sp.PayeeName, "reference": sp.Reference,
				"nextPaymentAmount": sp.Amount, "nextDate": day(sp.NextDate)}
			if sp.Recurring {
				e["recurrenceRule"] = map[string]any{"frequency": "MONTHLY", "interval": 1}
			}
			ps = append(ps, e)
		}
		reply(w, 200, map[string]any{"scheduledPayments": ps})
	case p == "cards":
		var cs []map[string]any
		for _, c := range f.Cards {
			cs = append(cs, map[string]any{"cardUid": c.UID, "endOfCardNumber": c.Last4, "enabled": c.Enabled,
				"posEnabled": c.Controls["pos"], "atmEnabled": c.Controls["atm"], "onlineEnabled": c.Controls["online"],
				"mobileWalletEnabled": c.Controls["mobileWallet"], "gamblingEnabled": c.Controls["gambling"],
				"magStripeEnabled": c.Controls["magStripe"]})
		}
		reply(w, 200, map[string]any{"cards": cs})
	default:
		fail(w, http.StatusNotFound, "not found")
	}
}

func parseDay(v string) (time.Time, bool) {
	t, err := time.Parse("2006-01-02", v)
	return t, err == nil
}

func (s *Server) spaces(w http.ResponseWriter, acct string) {
	var goals, spending []map[string]any
	for _, sp := range s.f.Spaces[acct] {
		if sp.Kind == "savings" {
			goals = append(goals, map[string]any{"savingsGoalUid": sp.UID, "name": sp.Name, "target": sp.Target,
				"totalSaved": sp.Balance, "savedPercentage": sp.SavedPercentage, "state": "ACTIVE"})
		} else {
			spending = append(spending, map[string]any{"spaceUid": sp.UID, "name": sp.Name, "balance": sp.Balance, "state": "ACTIVE"})
		}
	}
	reply(w, 200, map[string]any{"savingsGoals": goals, "spendingSpaces": spending})
}

func feedItemJSON(it starling.FeedItem) map[string]any {
	return map[string]any{
		"feedItemUid": it.UID, "categoryUid": it.CategoryUID, "amount": it.Amount, "sourceAmount": it.SourceAmount,
		"direction": it.Direction, "status": it.Status, "source": it.Source, "sourceSubType": it.SourceSubType,
		"updatedAt": stamp(it.UpdatedAt), "transactionTime": stamp(it.TransactionTime), "settlementTime": stamp(it.SettlementTime),
		"counterPartyType": it.CounterPartyType, "counterPartyUid": it.CounterPartyUID, "counterPartyName": it.CounterPartyName,
		"counterPartySubEntityIdentifier": it.CounterPartySortCode, "counterPartySubEntitySubIdentifier": it.CounterPartyAccountNumber,
		"totalFeeAmount": it.TotalFees, "reference": it.Reference, "country": it.Country,
		"spendingCategory": it.SpendingCategory, "userNote": it.UserNote,
		"hasReceipt": it.HasReceipt, "hasAttachment": it.HasAttachment,
	}
}

// feed serves /feed/account/{a}/category/{c}[/transactions-between|/{item}[/mastercard|/attachments]].
func (s *Server) feed(w http.ResponseWriter, q map[string][]string, seg []string) {
	if len(seg) < 5 || seg[1] != "account" || seg[3] != "category" {
		fail(w, 404, "not found")
		return
	}
	items := s.f.Feed[seg[2]+"/"+seg[4]]
	if len(seg) == 6 && seg[5] == "transactions-between" {
		get := func(k string) (time.Time, bool) {
			if len(q[k]) == 0 {
				return time.Time{}, false
			}
			t, err := time.Parse(time.RFC3339, q[k][0])
			return t, err == nil
		}
		min, ok1 := get("minTransactionTimestamp")
		max, ok2 := get("maxTransactionTimestamp")
		if !ok1 || !ok2 {
			fail(w, 400, "minTransactionTimestamp and maxTransactionTimestamp are required")
			return
		}
		if max.After(min.AddDate(1, 0, 0)) {
			fail(w, 400, "The date range between min and max must not exceed 1 year")
			return
		}
		out := []map[string]any{}
		for _, it := range items {
			if !it.TransactionTime.Before(min) && it.TransactionTime.Before(max) {
				out = append(out, feedItemJSON(it))
			}
		}
		reply(w, 200, map[string]any{"feedItems": out})
		return
	}
	if len(seg) < 6 {
		fail(w, 404, "not found")
		return
	}
	uid := seg[5]
	switch {
	case len(seg) == 6:
		for _, it := range items {
			if it.UID == uid {
				reply(w, 200, feedItemJSON(it))
				return
			}
		}
		fail(w, 404, "no such feed item")
	case len(seg) == 7 && seg[6] == "mastercard":
		if m, ok := s.f.Mastercard[uid]; ok {
			reply(w, 200, m)
			return
		}
		fail(w, 404, "no card details")
	case len(seg) == 7 && seg[6] == "attachments":
		reply(w, 200, map[string]any{"feedItemAttachments": s.f.Attachments[uid]})
	default:
		fail(w, 404, "not found")
	}
}

func (s *Server) standingOrders(w http.ResponseWriter, q map[string][]string, seg []string) {
	// payments/local/account/{a}/category/{c}/standing-orders[/{order}/upcoming-payments]
	key := seg[3] + "/" + seg[5]
	if len(seg) == 7 {
		var out []map[string]any
		for _, o := range s.f.StandingOrders[key] {
			out = append(out, map[string]any{"paymentOrderUid": o.UID, "payeeUid": o.PayeeUID, "amount": o.Amount, "reference": o.Reference,
				"categoryUid": o.CategoryUID, "nextDate": day(o.NextDate),
				"standingOrderRecurrence": map[string]any{"frequency": o.Frequency}})
		}
		reply(w, 200, map[string]any{"standingOrders": out})
		return
	}
	if len(seg) == 9 && seg[8] == "upcoming-payments" {
		n := 10
		if v := q["count"]; len(v) > 0 {
			var err error
			if n, err = strconv.Atoi(v[0]); err != nil || n < 1 || n > 100 {
				fail(w, 400, "count must be between 1 and 100")
				return
			}
		}
		dates := []string{}
		for i, d := range s.f.Upcoming[seg[7]] {
			if i < n {
				dates = append(dates, day(d))
			}
		}
		reply(w, 200, map[string]any{"nextPaymentDates": dates})
		return
	}
	fail(w, 404, "not found")
}
