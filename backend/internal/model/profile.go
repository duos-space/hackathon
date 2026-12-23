package model

type DemoProfile struct {
	ID       string `json:"demoProfileId"`
	Name     string `json:"displayName"`
	Category string `json:"category"`
	Document string `json:"document"`
	Phone    string `json:"phone"`
}

type Traveller struct {
	ID        string `json:"travellerId"`
	ProfileID string `json:"demoProfileId"`
	Name      string `json:"displayName"`
	Category  string `json:"category"`
}

type PassengerSelection struct {
	PassengerID, TravellerID, ProfileID string
}

type SavedTrip struct {
	ID                   string
	Session              Session
	CurrentTrip          *Trip
	OrderID, OrderStatus string
	UpdatedAt            string
}

type Page[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"nextCursor,omitempty"`
}
