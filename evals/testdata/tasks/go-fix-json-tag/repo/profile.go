// Package profile has a small user record.
package profile

// User is a user record decoded from JSON.
type User struct {
	Name  string `json:"name"`
	Email string `json:"emial"`
}
