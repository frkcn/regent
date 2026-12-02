package main

import "testing"

// Enter through create's questions must not change every later create: the offer to
// remember the answers starts on "No, just this once".
func TestRememberStartsOnNo(t *testing.T) {
	remember := true
	f := rememberField(&remember)
	if remember || f.GetValue() != false {
		t.Errorf("remember starts as %v (field %v), want false", remember, f.GetValue())
	}
}
