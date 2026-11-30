// Package ledger turns raw feed items into classified transactions: what is
// spending, income, an internal move, owner pay or a refund. Every analysis
// total depends on this classification.
package ledger

import (
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// Class says what a transaction is for analysis purposes.
type Class string

// The transaction classes.
const (
	Spending Class = "spending"
	Income   Class = "income"
	Internal Class = "internal"
	OwnerPay Class = "owner_pay"
	Refund   Class = "refund"
	Ignored  Class = "ignored"
)

// Txn is a feed item with its classification.
type Txn struct {
	starling.FeedItem
	Account, AccountName string
	Space                string // space name when CategoryUID is a space, else ""
	Class                Class
	Reason               string // why it has this class
	OwnerPayKind         string // "salary", "dividend", "drawings" or ""
	Pending              bool
	Local                time.Time // TransactionTime in Europe/London
}

// OtherHolder is another configured account holder.
type OtherHolder struct {
	Name, Type string
	Matches    []config.AccountMatch
}

// Rules configure the classifier for one account holder.
type Rules struct {
	HolderType      string // from AccountHolder.Type
	HolderName      string
	OwnAccounts     []config.AccountMatch
	CompanyAccounts []config.AccountMatch
	OtherHolders    []OtherHolder
	Spaces          map[string]string // category UID to space name, for this holder
	OwnAccountUIDs  map[string]bool   // this holder's Starling accounts
}
