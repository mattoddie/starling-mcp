package synth

import "time"

// bankHolidays are the England and Wales bank holidays (yyyy-mm-dd) for the
// years the generator is meant for. Outside these years only weekends are
// treated as non-working days.
var bankHolidays = map[string]bool{
	// 2022
	"2022-01-03": true, "2022-04-15": true, "2022-04-18": true, "2022-05-02": true, "2022-06-02": true,
	"2022-06-03": true, "2022-08-29": true, "2022-09-19": true, "2022-12-26": true, "2022-12-27": true,
	// 2023
	"2023-01-02": true, "2023-04-07": true, "2023-04-10": true, "2023-05-01": true, "2023-05-08": true,
	"2023-05-29": true, "2023-08-28": true, "2023-12-25": true, "2023-12-26": true,
	// 2024
	"2024-01-01": true, "2024-03-29": true, "2024-04-01": true, "2024-05-06": true, "2024-05-27": true,
	"2024-08-26": true, "2024-12-25": true, "2024-12-26": true,
	// 2025
	"2025-01-01": true, "2025-04-18": true, "2025-04-21": true, "2025-05-05": true, "2025-05-26": true,
	"2025-08-25": true, "2025-12-25": true, "2025-12-26": true,
	// 2026
	"2026-01-01": true, "2026-04-03": true, "2026-04-06": true, "2026-05-04": true, "2026-05-25": true,
	"2026-08-31": true, "2026-12-25": true, "2026-12-28": true,
	// 2027
	"2027-01-01": true, "2027-03-26": true, "2027-03-29": true, "2027-05-03": true, "2027-05-31": true,
	"2027-08-30": true, "2027-12-27": true, "2027-12-28": true,
}

func isWorkingDay(d time.Time) bool {
	if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return false
	}
	return !bankHolidays[d.Format("2006-01-02")]
}

// merchant is a source of one-off card noise. Amounts are in pence and skewed
// towards lo. A non-zero preauth makes the payment a pre-authorisation that
// shows as pending at that amount and settles at the real, lower amount.
type merchant struct {
	name, cat string
	lo, hi    int64
	weight    int
	online    bool
	hours     [2]int // local hour window, [from, to)
	preauth   int64
}

var personalMerchants = []merchant{
	{"Millbrook Fresh Market", "GROCERIES", 450, 6200, 14, false, [2]int{9, 20}, 0},
	{"Daleview Supermarket", "GROCERIES", 800, 9400, 10, false, [2]int{9, 21}, 0},
	{"Tanner's Corner Shop", "GROCERIES", 190, 1250, 8, false, [2]int{7, 22}, 0},
	{"Bean There Coffee", "COFFEE", 270, 640, 8, false, [2]int{7, 11}, 0},
	{"Roastwell", "COFFEE", 250, 720, 5, false, [2]int{7, 16}, 0},
	{"The Copper Kettle Kitchen", "EATING_OUT", 900, 3800, 4, false, [2]int{12, 15}, 0},
	{"Nonna Rosa Trattoria", "EATING_OUT", 2200, 8600, 2, false, [2]int{18, 22}, 0},
	{"Harbour Fish Bar", "EATING_OUT", 800, 1900, 3, false, [2]int{12, 21}, 0},
	{"Spiceroute Takeaway", "TAKEAWAY", 1400, 3400, 3, true, [2]int{18, 22}, 0},
	{"Crust Pizza Co", "TAKEAWAY", 1200, 2900, 2, true, [2]int{18, 22}, 0},
	{"Ridgeway Rail", "TRANSPORT", 550, 6400, 4, true, [2]int{6, 20}, 0},
	{"Cityline Travel", "TRANSPORT", 180, 480, 5, false, [2]int{6, 20}, 0},
	{"Hopcab", "TAXI", 650, 2400, 2, true, [2]int{8, 23}, 0},
	{"Haldane Fuel Stop", "FUEL", 3000, 7200, 4, false, [2]int{7, 20}, 10000},
	{"Linden & Co Home", "SHOPPING", 900, 5500, 2, false, [2]int{10, 18}, 0},
	{"Pageturner Books", "SHOPPING", 600, 2200, 2, true, [2]int{10, 22}, 0},
	{"Starlight Cinemas", "ENTERTAINMENT", 800, 2600, 1, false, [2]int{17, 22}, 0},
	{"Clipper Barbers", "PERSONAL_CARE", 1800, 2800, 1, false, [2]int{10, 17}, 0},
	{"Wellspring Pharmacy", "MEDICAL", 300, 2400, 2, false, [2]int{9, 18}, 0},
	{"Hammerstone DIY", "DIY", 500, 7800, 2, false, [2]int{9, 18}, 0},
	{"Fernhill Gifts", "GIFTS", 800, 4500, 1, true, [2]int{10, 21}, 0},
	{"Outerwear Outlet", "CLOTHES", 1500, 8500, 2, true, [2]int{10, 21}, 0},
	{"The Lamb & Flag", "DRINKS", 450, 3200, 3, false, [2]int{17, 23}, 0},
	{"Petbarn Supplies", "PETS", 700, 3900, 2, false, [2]int{10, 18}, 0},
}

var businessMerchants = []merchant{
	{"Cityline Travel", "TRAVEL", 180, 480, 6, false, [2]int{6, 20}, 0},
	{"Ridgeway Rail", "TRAVEL", 1200, 14800, 5, true, [2]int{6, 20}, 0},
	{"Haldane Fuel Stop", "VEHICLE_AND_FUEL_COSTS", 3000, 7200, 3, false, [2]int{7, 20}, 10000},
	{"Quillmark Stationery", "OFFICE_AND_POSTAGE_COSTS", 400, 4200, 4, false, [2]int{9, 17}, 0},
	{"Parcelpoint Post", "OFFICE_AND_POSTAGE_COSTS", 350, 1800, 3, false, [2]int{9, 17}, 0},
	{"Bean There Coffee", "FOOD_AND_DRINK", 270, 640, 5, false, [2]int{7, 11}, 0},
	{"Lunchbox Deli", "FOOD_AND_DRINK", 600, 1500, 4, false, [2]int{12, 14}, 0},
	{"Marlowe Meeting Rooms", "BUSINESS_ENTERTAINMENT", 1800, 9500, 2, true, [2]int{9, 17}, 0},
	{"Pixelgrid Components", "EQUIPMENT", 900, 8900, 2, true, [2]int{10, 20}, 0},
	{"Skillforge Courses", "TRAINING", 1900, 14900, 1, true, [2]int{10, 20}, 0},
}

// client is a business customer.
type client struct {
	name   string
	lo, hi int64
}

var irregularClients = []client{
	{"NORTHGATE LOGISTICS LTD", 180000, 650000},
	{"MARLOW & VANE LLP", 240000, 520000},
	{"HALCYON RETAIL GROUP", 150000, 480000},
}

// fixedPrices are the price points of merchants whose prices repeat, so that
// identical amounts at one merchant are not by themselves a signal.
var fixedPrices = map[string][]int64{
	"Bean There Coffee": {285, 320, 395},
	"Roastwell":         {260, 310, 380},
	"Cityline Travel":   {180, 240, 360},
	"Lunchbox Deli":     {650, 795, 895},
}

var personalTailPrefixes = []string{"Alder", "Bramley", "Calloway", "Dovecote", "Elmstead", "Fairlight", "Garrow", "Heron", "Ivybridge", "Jessop",
	"Kingsley", "Larchmont", "Marram", "Nethercott", "Ormsby", "Pennine", "Quarry", "Rushmere", "Sedgwick", "Thornley"}

var personalTailTypes = [][2]string{{"Bakery", "GROCERIES"}, {"Butchers", "GROCERIES"}, {"Cafe", "COFFEE"}, {"Bistro", "EATING_OUT"},
	{"Chippy", "TAKEAWAY"}, {"Hardware", "DIY"}, {"Florist", "GIFTS"}, {"Pharmacy", "MEDICAL"}, {"Barbers", "PERSONAL_CARE"}, {"Garage", "CAR"},
	{"Newsagent", "GENERAL"}, {"Boutique", "CLOTHES"}, {"Pub", "DRINKS"}, {"Pet Store", "PETS"}, {"Taxis", "TAXI"}, {"Gift Shop", "GIFTS"}}

var businessTailPrefixes = []string{"Alder", "Bramley", "Calloway", "Dovecote", "Elmstead", "Fairlight", "Garrow", "Heron", "Ivybridge", "Jessop"}

var businessTailTypes = [][2]string{{"Print Shop", "OFFICE_AND_POSTAGE_COSTS"}, {"Cafe", "FOOD_AND_DRINK"}, {"Taxis", "TRAVEL"},
	{"Stationers", "OFFICE_AND_POSTAGE_COSTS"}, {"Electronics", "EQUIPMENT"}, {"Parking", "TRAVEL"}}
