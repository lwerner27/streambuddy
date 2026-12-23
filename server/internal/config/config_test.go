package config

import "testing"

func TestConfigValidate(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{name: "empty password rejected", cfg: Config{}, wantErr: true},
		{name: "default friends rejected", cfg: Config{Password: "friends"}, wantErr: true},
		{name: "placeholder rejected", cfg: Config{Password: "change-me-to-something-secret"}, wantErr: true},
		{name: "short password rejected", cfg: Config{Password: "1234567"}, wantErr: true},
		{name: "strong password allowed", cfg: Config{Password: "s3cur3-fr1ends!"}, wantErr: false},
		{name: "dev mode allows friends", cfg: Config{DevMode: true, Password: "friends"}, wantErr: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
}
