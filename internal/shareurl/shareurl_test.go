package shareurl

import "testing"

func TestRedactDropsShareCredentials(t *testing.T) {
	cases := map[string]string{
		// The tunnel's share URL shape: room + ticket (+ kx_pub), maybe a fragment.
		"https://relay.example.com/s/abc123?proto=2&room_id=r1&auth_ticket=T0k&kx_pub=KP#token=FR": "https://relay.example.com/s/abc123?proto=2&room_id=r1",
		"https://relay.example.com/s/abc123?renew_token=RN&room_id=r1":                             "https://relay.example.com/s/abc123?room_id=r1",
		// Nothing secret: byte-identical.
		"https://relay.example.com/s/abc123?room_id=r1": "https://relay.example.com/s/abc123?room_id=r1",
		"https://relay.example.com/s/abc123":            "https://relay.example.com/s/abc123",
		"":                                              "",
		// Not a URL: the pattern fallback cuts the secrets where they sit.
		"join https://relay.example.com/s/x?auth_ticket=T0k now": "join https://relay.example.com/s/x now",
		"auth_ticket=abc renew_token=def":                        " ",
	}
	for in, want := range cases {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}
