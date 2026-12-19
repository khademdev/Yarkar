package profile

import (
	"encoding/json"
	"testing"
)

func TestUserDecode(t *testing.T) {
	var u User
	if err := json.Unmarshal([]byte(`{"name":"Sara","email":"sara@example.com"}`), &u); err != nil {
		t.Fatal(err)
	}
	if u.Name != "Sara" || u.Email != "sara@example.com" {
		t.Errorf("decoded = %+v", u)
	}
}
