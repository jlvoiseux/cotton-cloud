package databases

import (
	"net/url"
	"strings"
	"testing"
)

// DocumentDB passwords may hold characters a URI reserves.
func TestMongoExporterEscapesCredentials(t *testing.T) {
	e := MongoExporter("db.internal", 27017, "admin", "p@ss:w/rd#?%")
	u, err := url.Parse(strings.TrimPrefix(e.Env[0], "MONGODB_URI="))
	if err != nil {
		t.Fatal(err)
	}
	if pw, _ := u.User.Password(); pw != "p@ss:w/rd#?%" || u.Host != "db.internal:27017" {
		t.Errorf("password %q, host %q", pw, u.Host)
	}
}
