package starling

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"time"
	_ "time/tzdata" // Europe/London must resolve in minimal containers
)

const (
	apiPrefix     = "/api/v2"
	timestampFmt  = "2006-01-02T15:04:05.000Z"
	dateFmt       = "2006-01-02"
	feedChunkDays = 364
)

func ts(t time.Time) string { return t.UTC().Format(timestampFmt) }

// date formats the UK calendar day of t: the API's date parameters are UK days,
// and a London midnight in summer is the previous day in UTC.
func date(t time.Time) string { return t.In(london).Format(dateFmt) }

var london = func() *time.Location {
	l, err := time.LoadLocation("Europe/London")
	if err != nil {
		panic("starling: Europe/London unavailable: " + err.Error())
	}
	return l
}()

var uidRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// checkUIDs refuses an identifier that could change the path it is put in.
func checkUIDs(uids ...string) error {
	for _, u := range uids {
		if !uidRe.MatchString(u) {
			return fmt.Errorf("invalid identifier %q: UIDs are letters, digits and hyphens, at most 64", u)
		}
	}
	return nil
}

// wireDate decodes the API's "date" fields (2024-01-31); empty is the zero time.
type wireDate string

func (d wireDate) time() time.Time {
	t, err := time.Parse(dateFmt, string(d))
	if err != nil {
		return time.Time{}
	}
	return t
}

// Identity returns what the access token is and what it may do.
func (c *Client) Identity(ctx context.Context) (TokenIdentity, error) {
	var w struct {
		AccountHolderUID string   `json:"accountHolderUid"`
		Scopes           []string `json:"scopes"`
		ExpiresInSeconds int64    `json:"expiresInSeconds"`
	}
	if err := c.Get(ctx, apiPrefix+"/identity/token", nil, &w); err != nil {
		return TokenIdentity{}, err
	}
	return TokenIdentity{w.AccountHolderUID, w.Scopes, w.ExpiresInSeconds}, nil
}

// AccountHolder returns the token's account holder.
func (c *Client) AccountHolder(ctx context.Context) (AccountHolder, error) {
	var w struct {
		UID  string `json:"accountHolderUid"`
		Type string `json:"accountHolderType"`
	}
	if err := c.Get(ctx, apiPrefix+"/account-holder", nil, &w); err != nil {
		return AccountHolder{}, err
	}
	return AccountHolder{w.UID, w.Type}, nil
}

// HolderName returns the account holder's name.
func (c *Client) HolderName(ctx context.Context) (string, error) {
	var w struct {
		Name string `json:"accountHolderName"`
	}
	err := c.Get(ctx, apiPrefix+"/account-holder/name", nil, &w)
	return w.Name, err
}

// Accounts lists the holder's accounts.
func (c *Client) Accounts(ctx context.Context) ([]Account, error) {
	var w struct {
		Accounts []struct {
			UID             string    `json:"accountUid"`
			Name            string    `json:"name"`
			Type            string    `json:"accountType"`
			Currency        string    `json:"currency"`
			DefaultCategory string    `json:"defaultCategory"`
			CreatedAt       time.Time `json:"createdAt"`
		} `json:"accounts"`
	}
	if err := c.Get(ctx, apiPrefix+"/accounts", nil, &w); err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(w.Accounts))
	for _, a := range w.Accounts {
		out = append(out, Account{a.UID, a.Name, a.Type, a.Currency, a.DefaultCategory, a.CreatedAt})
	}
	return out, nil
}

// Balance returns an account's balances.
func (c *Client) Balance(ctx context.Context, accountUID string) (Balance, error) {
	if err := checkUIDs(accountUID); err != nil {
		return Balance{}, err
	}
	var w struct {
		Cleared      Money `json:"clearedBalance"`
		Effective    Money `json:"effectiveBalance"`
		Pending      Money `json:"pendingTransactions"`
		TotalCleared Money `json:"totalClearedBalance"`
		TotalEff     Money `json:"totalEffectiveBalance"`
	}
	if err := c.Get(ctx, apiPrefix+"/accounts/"+accountUID+"/balance", nil, &w); err != nil {
		return Balance{}, err
	}
	return Balance{w.Cleared, w.Effective, w.Pending, w.TotalCleared, w.TotalEff}, nil
}

// Identifiers returns an account's number, sort code, IBAN and BIC.
func (c *Client) Identifiers(ctx context.Context, accountUID string) (Identifiers, error) {
	if err := checkUIDs(accountUID); err != nil {
		return Identifiers{}, err
	}
	var w struct {
		AccountIdentifier string `json:"accountIdentifier"`
		BankIdentifier    string `json:"bankIdentifier"`
		IBAN              string `json:"iban"`
		BIC               string `json:"bic"`
	}
	if err := c.Get(ctx, apiPrefix+"/accounts/"+accountUID+"/identifiers", nil, &w); err != nil {
		return Identifiers{}, err
	}
	return Identifiers{w.AccountIdentifier, w.BankIdentifier, w.IBAN, w.BIC}, nil
}

// Spaces lists an account's savings goals and spending spaces.
func (c *Client) Spaces(ctx context.Context, accountUID string) ([]Space, error) {
	if err := checkUIDs(accountUID); err != nil {
		return nil, err
	}
	var w struct {
		SavingsGoals []struct {
			UID             string `json:"savingsGoalUid"`
			Name            string `json:"name"`
			Target          Money  `json:"target"`
			TotalSaved      Money  `json:"totalSaved"`
			SavedPercentage int    `json:"savedPercentage"`
		} `json:"savingsGoals"`
		SpendingSpaces []struct {
			UID     string `json:"spaceUid"`
			Name    string `json:"name"`
			Balance Money  `json:"balance"`
		} `json:"spendingSpaces"`
	}
	if err := c.Get(ctx, apiPrefix+"/account/"+accountUID+"/spaces", nil, &w); err != nil {
		return nil, err
	}
	var out []Space
	for _, g := range w.SavingsGoals {
		out = append(out, Space{UID: g.UID, Category: g.UID, Name: g.Name, Kind: "savings", Balance: g.TotalSaved, Target: g.Target, SavedPercentage: g.SavedPercentage})
	}
	for _, s := range w.SpendingSpaces {
		out = append(out, Space{UID: s.UID, Category: s.UID, Name: s.Name, Kind: "spending", Balance: s.Balance})
	}
	return out, nil
}

type wireFeedItem struct {
	UID                 string    `json:"feedItemUid"`
	CategoryUID         string    `json:"categoryUid"`
	Amount              Money     `json:"amount"`
	SourceAmount        Money     `json:"sourceAmount"`
	Direction           string    `json:"direction"`
	UpdatedAt           time.Time `json:"updatedAt"`
	TransactionTime     time.Time `json:"transactionTime"`
	SettlementTime      time.Time `json:"settlementTime"`
	Source              string    `json:"source"`
	SourceSubType       string    `json:"sourceSubType"`
	Status              string    `json:"status"`
	CounterPartyType    string    `json:"counterPartyType"`
	CounterPartyUID     string    `json:"counterPartyUid"`
	CounterPartyName    string    `json:"counterPartyName"`
	SubEntityIdentifier string    `json:"counterPartySubEntityIdentifier"`
	SubEntitySubID      string    `json:"counterPartySubEntitySubIdentifier"`
	TotalFeeAmount      Money     `json:"totalFeeAmount"`
	Reference           string    `json:"reference"`
	Country             string    `json:"country"`
	SpendingCategory    string    `json:"spendingCategory"`
	UserNote            string    `json:"userNote"`
	HasAttachment       bool      `json:"hasAttachment"`
	HasReceipt          bool      `json:"hasReceipt"`
}

func (w wireFeedItem) item() FeedItem {
	return FeedItem{
		UID: w.UID, CategoryUID: w.CategoryUID, Amount: w.Amount, SourceAmount: w.SourceAmount,
		Direction: w.Direction, Status: w.Status, Source: w.Source, SourceSubType: w.SourceSubType,
		CounterPartyType: w.CounterPartyType, CounterPartyUID: w.CounterPartyUID, CounterPartyName: w.CounterPartyName,
		CounterPartySortCode: w.SubEntityIdentifier, CounterPartyAccountNumber: w.SubEntitySubID,
		Reference: w.Reference, Country: w.Country, SpendingCategory: w.SpendingCategory, UserNote: w.UserNote,
		TransactionTime: w.TransactionTime, SettlementTime: w.SettlementTime, UpdatedAt: w.UpdatedAt,
		HasReceipt: w.HasReceipt, HasAttachment: w.HasAttachment, TotalFees: w.TotalFeeAmount,
	}
}

func feedPath(accountUID, categoryUID string) string {
	return apiPrefix + "/feed/account/" + accountUID + "/category/" + categoryUID
}

// Feed returns the feed items of one category with a transaction time in
// [from, to). The API accepts at most a year per request, so longer windows
// are fetched in chunks of 364 days and de-duplicated by UID, keeping the
// most recently updated copy.
func (c *Client) Feed(ctx context.Context, accountUID, categoryUID string, from, to time.Time) ([]FeedItem, error) {
	if err := checkUIDs(accountUID, categoryUID); err != nil {
		return nil, err
	}
	var out []FeedItem
	index := map[string]int{}
	for start := from.UTC(); start.Before(to); {
		end := start.AddDate(0, 0, feedChunkDays)
		if end.After(to) {
			end = to.UTC()
		}
		q := url.Values{"minTransactionTimestamp": {ts(start)}, "maxTransactionTimestamp": {ts(end)}}
		var w struct {
			FeedItems []wireFeedItem `json:"feedItems"`
		}
		if err := c.Get(ctx, feedPath(accountUID, categoryUID)+"/transactions-between", q, &w); err != nil {
			return nil, err
		}
		for _, wi := range w.FeedItems {
			it := wi.item()
			if i, ok := index[it.UID]; ok {
				if it.UpdatedAt.After(out[i].UpdatedAt) {
					out[i] = it
				}
				continue
			}
			index[it.UID] = len(out)
			out = append(out, it)
		}
		start = end
	}
	return out, nil
}

// FeedItem returns one feed item.
func (c *Client) FeedItem(ctx context.Context, accountUID, categoryUID, itemUID string) (FeedItem, error) {
	if err := checkUIDs(accountUID, categoryUID, itemUID); err != nil {
		return FeedItem{}, err
	}
	var w wireFeedItem
	if err := c.Get(ctx, feedPath(accountUID, categoryUID)+"/"+itemUID, nil, &w); err != nil {
		return FeedItem{}, err
	}
	return w.item(), nil
}

// MastercardDetails returns the card-payment details of a feed item as the API sent them.
func (c *Client) MastercardDetails(ctx context.Context, accountUID, categoryUID, itemUID string) (map[string]any, error) {
	if err := checkUIDs(accountUID, categoryUID, itemUID); err != nil {
		return nil, err
	}
	var out map[string]any
	err := c.Get(ctx, feedPath(accountUID, categoryUID)+"/"+itemUID+"/mastercard", nil, &out)
	return out, err
}

// Attachments lists a feed item's attachments as the API sent them.
func (c *Client) Attachments(ctx context.Context, accountUID, categoryUID, itemUID string) ([]map[string]any, error) {
	if err := checkUIDs(accountUID, categoryUID, itemUID); err != nil {
		return nil, err
	}
	var w struct {
		Items []map[string]any `json:"feedItemAttachments"`
	}
	err := c.Get(ctx, feedPath(accountUID, categoryUID)+"/"+itemUID+"/attachments", nil, &w)
	return w.Items, err
}

// FeedExport returns the account's statement as CSV for the UK (Europe/London) days from from to to.
func (c *Client) FeedExport(ctx context.Context, accountUID string, from, to time.Time) (string, error) {
	if err := checkUIDs(accountUID); err != nil {
		return "", err
	}
	q := url.Values{"start": {date(from)}, "end": {date(to)}}
	b, _, err := c.GetRaw(ctx, apiPrefix+"/accounts/"+accountUID+"/feed-export", q, "text/csv")
	return string(b), err
}

// Mandates lists an account's direct debit mandates.
func (c *Client) Mandates(ctx context.Context, accountUID string) ([]Mandate, error) {
	if err := checkUIDs(accountUID); err != nil {
		return nil, err
	}
	var w struct {
		Mandates []struct {
			UID         string    `json:"uid"`
			Reference   string    `json:"reference"`
			Status      string    `json:"status"`
			Created     time.Time `json:"created"`
			Cancelled   time.Time `json:"cancelled"`
			Originator  string    `json:"originatorName"`
			AccountUID  string    `json:"accountUid"`
			CategoryUID string    `json:"categoryUid"`
			LastPayment *struct {
				Date   wireDate `json:"lastDate"`
				Amount Money    `json:"lastAmount"`
			} `json:"lastPayment"`
		} `json:"mandates"`
	}
	if err := c.Get(ctx, apiPrefix+"/direct-debit/mandates/account/"+accountUID, nil, &w); err != nil {
		return nil, err
	}
	out := make([]Mandate, 0, len(w.Mandates))
	for _, m := range w.Mandates {
		md := Mandate{UID: m.UID, Reference: m.Reference, Originator: m.Originator, Status: m.Status,
			AccountUID: m.AccountUID, CategoryUID: m.CategoryUID, Created: m.Created, Cancelled: m.Cancelled}
		if m.LastPayment != nil {
			md.LastPayment = &MandatePayment{Date: m.LastPayment.Date.time(), Amount: m.LastPayment.Amount}
		}
		out = append(out, md)
	}
	return out, nil
}

// MandatePayments lists a mandate's payments made on or after since.
func (c *Client) MandatePayments(ctx context.Context, mandateUID string, since time.Time) ([]MandatePayment, error) {
	if err := checkUIDs(mandateUID); err != nil {
		return nil, err
	}
	var w struct {
		Payments []struct {
			Amount    Money     `json:"paymentAmount"`
			CreatedAt time.Time `json:"createdAt"`
		} `json:"directDebitPayments"`
	}
	q := url.Values{"since": {date(since)}}
	if err := c.Get(ctx, apiPrefix+"/direct-debit/mandates/"+mandateUID+"/payments", q, &w); err != nil {
		return nil, err
	}
	out := make([]MandatePayment, 0, len(w.Payments))
	for _, p := range w.Payments {
		out = append(out, MandatePayment{Date: p.CreatedAt, Amount: p.Amount})
	}
	return out, nil
}

func standingOrdersPath(accountUID, categoryUID string) string {
	return apiPrefix + "/payments/local/account/" + accountUID + "/category/" + categoryUID + "/standing-orders"
}

// StandingOrders lists the standing orders of an account's category.
func (c *Client) StandingOrders(ctx context.Context, accountUID, categoryUID string) ([]StandingOrder, error) {
	if err := checkUIDs(accountUID, categoryUID); err != nil {
		return nil, err
	}
	var w struct {
		StandingOrders []struct {
			UID         string   `json:"paymentOrderUid"`
			PayeeUID    string   `json:"payeeUid"`
			Amount      Money    `json:"amount"`
			Reference   string   `json:"reference"`
			CategoryUID string   `json:"categoryUid"`
			NextDate    wireDate `json:"nextDate"`
			Recurrence  struct {
				Frequency string `json:"frequency"`
			} `json:"standingOrderRecurrence"`
		} `json:"standingOrders"`
	}
	if err := c.Get(ctx, standingOrdersPath(accountUID, categoryUID), nil, &w); err != nil {
		return nil, err
	}
	out := make([]StandingOrder, 0, len(w.StandingOrders))
	for _, s := range w.StandingOrders {
		out = append(out, StandingOrder{UID: s.UID, PayeeUID: s.PayeeUID, Reference: s.Reference, CategoryUID: s.CategoryUID,
			Amount: s.Amount, Frequency: s.Recurrence.Frequency, NextDate: s.NextDate.time()})
	}
	return out, nil
}

// StandingOrderUpcoming returns the next count (1 to 100) payment dates of a standing order.
func (c *Client) StandingOrderUpcoming(ctx context.Context, accountUID, categoryUID, orderUID string, count int) ([]time.Time, error) {
	if err := checkUIDs(accountUID, categoryUID, orderUID); err != nil {
		return nil, err
	}
	var w struct {
		Dates []wireDate `json:"nextPaymentDates"`
	}
	q := url.Values{"count": {fmt.Sprint(count)}}
	if err := c.Get(ctx, standingOrdersPath(accountUID, categoryUID)+"/"+orderUID+"/upcoming-payments", q, &w); err != nil {
		return nil, err
	}
	out := make([]time.Time, 0, len(w.Dates))
	for _, d := range w.Dates {
		out = append(out, d.time())
	}
	return out, nil
}

// Payees lists the holder's saved payees.
func (c *Client) Payees(ctx context.Context) ([]Payee, error) {
	var w struct {
		Payees []struct {
			UID      string `json:"payeeUid"`
			Name     string `json:"payeeName"`
			Type     string `json:"payeeType"`
			Accounts []struct {
				UID               string `json:"payeeAccountUid"`
				Description       string `json:"description"`
				AccountIdentifier string `json:"accountIdentifier"`
				BankIdentifier    string `json:"bankIdentifier"`
			} `json:"accounts"`
		} `json:"payees"`
	}
	if err := c.Get(ctx, apiPrefix+"/payees", nil, &w); err != nil {
		return nil, err
	}
	out := make([]Payee, 0, len(w.Payees))
	for _, p := range w.Payees {
		pe := Payee{UID: p.UID, Name: p.Name, Type: p.Type}
		for _, a := range p.Accounts {
			pe.Accounts = append(pe.Accounts, PayeeAccount{UID: a.UID, Description: a.Description,
				SortCode: a.BankIdentifier, AccountNumber: a.AccountIdentifier})
		}
		out = append(out, pe)
	}
	return out, nil
}

// PayeePayments lists payments to one of a payee's accounts made on or after
// since. payeeAccountUID is the payee's account (PayeeAccount.UID, from Payees),
// not the holder's: Starling refuses a holder account with a 403. Only the
// fields the endpoint provides are set on each FeedItem.
func (c *Client) PayeePayments(ctx context.Context, payeeUID, payeeAccountUID string, since time.Time) ([]FeedItem, error) {
	if err := checkUIDs(payeeUID, payeeAccountUID); err != nil {
		return nil, err
	}
	var w struct {
		Payments []struct {
			UID              string    `json:"paymentUid"`
			Amount           Money     `json:"amount"`
			PaymentAmount    Money     `json:"paymentAmount"`
			Reference        string    `json:"reference"`
			CreatedAt        time.Time `json:"createdAt"`
			SpendingCategory string    `json:"spendingCategory"`
		} `json:"payments"`
	}
	q := url.Values{"since": {date(since)}}
	if err := c.Get(ctx, apiPrefix+"/payees/"+payeeUID+"/account/"+payeeAccountUID+"/payments", q, &w); err != nil {
		return nil, err
	}
	out := make([]FeedItem, 0, len(w.Payments))
	for _, p := range w.Payments {
		amt := p.PaymentAmount
		if amt == (Money{}) {
			amt = p.Amount
		}
		out = append(out, FeedItem{UID: p.UID, Amount: amt, Reference: p.Reference,
			TransactionTime: p.CreatedAt, SpendingCategory: p.SpendingCategory})
	}
	return out, nil
}

// ScheduledPayments lists scheduled payments to one of a payee's accounts.
// payeeAccountUID is the payee's account (PayeeAccount.UID, from Payees), not
// the holder's: Starling refuses a holder account with a 403.
func (c *Client) ScheduledPayments(ctx context.Context, payeeUID, payeeAccountUID string) ([]ScheduledPayment, error) {
	if err := checkUIDs(payeeUID, payeeAccountUID); err != nil {
		return nil, err
	}
	var w struct {
		Scheduled []struct {
			PayeeUID    string          `json:"payeeUid"`
			CategoryUID string          `json:"categoryUid"`
			Recipient   string          `json:"recipientName"`
			Reference   string          `json:"reference"`
			Amount      Money           `json:"nextPaymentAmount"`
			NextDate    wireDate        `json:"nextDate"`
			Recurrence  *map[string]any `json:"recurrenceRule"`
		} `json:"scheduledPayments"`
	}
	if err := c.Get(ctx, apiPrefix+"/payees/"+payeeUID+"/account/"+payeeAccountUID+"/scheduled-payments", nil, &w); err != nil {
		return nil, err
	}
	out := make([]ScheduledPayment, 0, len(w.Scheduled))
	for _, s := range w.Scheduled {
		out = append(out, ScheduledPayment{PayeeUID: s.PayeeUID, CategoryUID: s.CategoryUID, PayeeName: s.Recipient, Reference: s.Reference,
			Amount: s.Amount, NextDate: s.NextDate.time(), Recurring: s.Recurrence != nil})
	}
	return out, nil
}

// Cards lists the holder's cards. Type and AccountUID are not available from the API and stay empty.
func (c *Client) Cards(ctx context.Context) ([]Card, error) {
	var w struct {
		Cards []struct {
			UID       string `json:"cardUid"`
			Last4     string `json:"endOfCardNumber"`
			Enabled   bool   `json:"enabled"`
			POS       bool   `json:"posEnabled"`
			ATM       bool   `json:"atmEnabled"`
			Online    bool   `json:"onlineEnabled"`
			Wallet    bool   `json:"mobileWalletEnabled"`
			Gambling  bool   `json:"gamblingEnabled"`
			MagStripe bool   `json:"magStripeEnabled"`
		} `json:"cards"`
	}
	if err := c.Get(ctx, apiPrefix+"/cards", nil, &w); err != nil {
		return nil, err
	}
	out := make([]Card, 0, len(w.Cards))
	for _, k := range w.Cards {
		out = append(out, Card{UID: k.UID, Last4: k.Last4, Enabled: k.Enabled, Controls: map[string]bool{
			"pos": k.POS, "atm": k.ATM, "online": k.Online, "mobileWallet": k.Wallet,
			"gambling": k.Gambling, "magStripe": k.MagStripe,
		}})
	}
	return out, nil
}
