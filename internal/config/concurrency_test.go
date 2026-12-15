package config

import (
	"testing"
)

func TestRoleConcurrencyConfigDefaultsAndBounds(t *testing.T) {
	c, err := Load("")
	if err != nil || c.Model.RoleConcurrency != 5 || c.Database.MaxConnections != 16 {
		t.Fatal(c.Model.RoleConcurrency, c.Database.MaxConnections, err)
	}
	for _, n := range []string{"0", "1", "32"} {
		t.Setenv("LUNARVOW_MODEL_ROLE_CONCURRENCY", n)
		c, err = Load("")
		if err != nil || n == "0" && c.Model.RoleConcurrency != 5 {
			t.Fatal(n, err)
		}
	}
	for _, n := range []string{"-1", "33", "invalid"} {
		t.Setenv("LUNARVOW_MODEL_ROLE_CONCURRENCY", n)
		if _, err = Load(""); err == nil {
			t.Fatal("accepted invalid concurrency", n)
		}
	}
}

func TestDatabaseConnectionPoolBounds(t *testing.T) {
	t.Setenv("LUNARVOW_DB_PASSWORD", "fixture")
	for _, n := range []int{8, 16, 64} {
		c := Config{Database: Database{Host: "127.0.0.1", Port: 5432, Name: "test", User: "test", SSLMode: "disable", MaxConnections: n}}
		if _, err := c.DatabasePassword(); err != nil {
			t.Fatal(n, err)
		}
		c.Database.MaxConnections = 65
		if _, err := c.DatabasePassword(); err == nil {
			t.Fatal("unbounded connections")
		}
	}
}
