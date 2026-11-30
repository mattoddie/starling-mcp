package starling

import "time"

// TokenIdentity describes the access token in use.
type TokenIdentity struct {
	AccountHolderUID string
	Scopes           []string
	ExpiresInSeconds int64
}

// AccountHolder is the holder the token belongs to. Type is INDIVIDUAL,
// JOINT, BUSINESS, SOLE_TRADER, ...
type AccountHolder struct{ UID, Type string }

// Account is one Starling account.
type Account struct {
	UID, Name, Type, Currency, DefaultCategory string
	CreatedAt                                  time.Time
}

// Balance holds an account's balances.
type Balance struct {
	Cleared, Effective, PendingTransactions, TotalCleared, TotalEffective Money
}

// Identifiers are an account's bank identifiers.
type Identifiers struct{ AccountNumber, SortCode, IBAN, BIC string }

// Space is a savings goal or a spending space. Kind is "savings" or "spending".
// Category is the space's own UID: a space is a category of the account, so it is
// the categoryUid to use with the feed endpoints.
type Space struct {
	UID, Name, Kind string
	Balance, Target Money
	SavedPercentage int
	Category        string
}

// FeedItem is one transaction in an account's feed.
type FeedItem struct {
	UID, CategoryUID                                    string
	Amount, SourceAmount                                Money
	Direction, Status, Source, SourceSubType            string
	CounterPartyType, CounterPartyUID, CounterPartyName string
	CounterPartySortCode, CounterPartyAccountNumber     string
	Reference, Country, SpendingCategory, UserNote      string
	TransactionTime, SettlementTime, UpdatedAt          time.Time
	HasReceipt, HasAttachment                           bool
	TotalFees                                           Money
}

// Mandate is a direct debit mandate.
type Mandate struct {
	UID, Reference, Originator, Status, AccountUID, CategoryUID string
	Created, Cancelled                                          time.Time
	LastPayment                                                 *MandatePayment
}

// MandatePayment is one direct debit payment.
type MandatePayment struct {
	Date   time.Time
	Amount Money
}

// StandingOrder is a recurring payment. PayeeName is not provided by the
// standing orders endpoint and stays empty: look it up from PayeeUID in the
// payees list.
type StandingOrder struct {
	UID, Reference, PayeeName, PayeeUID, CategoryUID string
	Amount                                           Money
	Frequency                                        string
	NextDate                                         time.Time
}

// Payee is a saved payee.
type Payee struct {
	UID, Name, Type string
	Accounts        []PayeeAccount
}

// PayeeAccount is one of a payee's accounts.
type PayeeAccount struct{ UID, Description, SortCode, AccountNumber string }

// ScheduledPayment is an upcoming or recurring payment to a payee.
type ScheduledPayment struct {
	PayeeUID, PayeeName, Reference string
	CategoryUID                    string // the category (of the account or a space) it is paid from
	Amount                         Money
	NextDate                       time.Time
	Recurring                      bool
}

// Card is a payment card. Type and AccountUID are not provided by the cards
// endpoint and stay empty.
type Card struct {
	UID, Last4, Type string
	Enabled          bool
	Controls         map[string]bool
	AccountUID       string
}
