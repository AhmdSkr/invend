// Package report is everything about the reports that is not HTTP: which
// reports there are, how their parameters are read, how they are run into one
// shape of table, and how that table is worded for a page or written as a
// document.
package report

// Name identifies a report.
type Name string

// The reports.
const (
	Profit            Name = "profit"
	SalesAndPurchases Name = "sales-and-purchases"
	StockMovement     Name = "stock-movement"
	StockValue        Name = "stock-value"
	Losses            Name = "losses"
)

// Def describes one report: what it is called, which parameters it takes and
// which groupings it has. The first of Groups is the default; a report with no
// groupings has none.
type Def struct {
	Name        Name
	Title       string
	Blurb       string
	HasPeriod   bool
	Groups      []string
	HasCategory bool
	HasSearch   bool
}

var defs = []Def{
	{
		Name: Profit, Title: "Profit",
		Blurb:     "How much you earned on what you sold, after the cost of the goods.",
		HasPeriod: true, Groups: []string{"day", "week", "month", "item", "category"}, HasCategory: true,
	},
	{
		Name: SalesAndPurchases, Title: "Sales and purchases",
		Blurb:     "What you sold and what you bought, in units and money.",
		HasPeriod: true, Groups: []string{"day", "item"}, HasCategory: true,
	},
	{
		Name: StockMovement, Title: "Stock movement",
		Blurb:     "How the stock of each item changed, from opening to closing.",
		HasPeriod: true, HasCategory: true, HasSearch: true,
	},
	{
		Name: StockValue, Title: "Stock value",
		Blurb:  "What the stock you hold now is worth.",
		Groups: []string{"item", "category"}, HasCategory: true,
	},
	{
		Name: Losses, Title: "Losses",
		Blurb:     "What was wasted and what stocktakes found missing or extra.",
		HasPeriod: true, Groups: []string{"day", "item"}, HasCategory: true,
	},
}

// Defs lists every report, in the order to offer them.
func Defs() []Def {
	out := make([]Def, len(defs))
	for i, d := range defs {
		d.Groups = append([]string(nil), d.Groups...)
		out[i] = d
	}
	return out
}

// Lookup finds a report by its name.
func Lookup(name string) (Def, bool) {
	for _, d := range Defs() {
		if string(d.Name) == name {
			return d, true
		}
	}
	return Def{}, false
}

// DefaultGroup is the grouping used when none is asked for, empty for a report
// with none.
func (d Def) DefaultGroup() string {
	if len(d.Groups) == 0 {
		return ""
	}
	return d.Groups[0]
}

func (d Def) hasGroup(g string) bool {
	for _, x := range d.Groups {
		if x == g {
			return true
		}
	}
	return false
}
