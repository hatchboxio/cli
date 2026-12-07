package picker

import "testing"

func TestEnterDoesNothingUntilTheUserMoves(t *testing.T) {
	m := model{options: []string{"shop-staging (staging)", "shop (production)"}, cursor: -1}
	if done, _ := m.key([]byte("\r")); done {
		t.Fatal("Enter chose an option with nothing selected")
	}
}

func TestFirstArrowLandsOnTheFirstOption(t *testing.T) {
	for _, key := range []string{"\x1b[A", "\x1b[B"} {
		m := model{options: []string{"staging", "production"}, cursor: -1}
		m.key([]byte(key))
		if m.cursor != 0 {
			t.Errorf("%q: cursor = %d, want 0", key, m.cursor)
		}
	}
}

func TestChoosing(t *testing.T) {
	m := model{options: []string{"staging", "production"}, cursor: -1}
	m.key([]byte("\x1b[B"))
	m.key([]byte("\x1b[B"))
	m.key([]byte("\x1b[B")) // stays on the last one
	if done, _ := m.key([]byte("\r")); !done || m.cursor != 1 {
		t.Errorf("done = %v, cursor = %d", done, m.cursor)
	}
}

func TestEscapeCancels(t *testing.T) {
	m := model{options: []string{"staging"}, cursor: -1}
	if _, err := m.key([]byte("\x1b")); err != ErrCancelled {
		t.Errorf("err = %v", err)
	}
}

func TestKeysThatArriveTogether(t *testing.T) {
	m := model{options: []string{"staging", "production"}, cursor: -1}
	if done, err := m.keys([]byte("\x1b[B\x1b[B\r")); !done || err != nil || m.cursor != 1 {
		t.Errorf("done = %v, err = %v, cursor = %d", done, err, m.cursor)
	}
}
