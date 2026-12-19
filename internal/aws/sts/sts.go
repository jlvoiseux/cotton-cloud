// Package sts serves STS: the caller's identity, and role sessions. A
// session is a set of temporary credentials for a role; requests signed
// with its access key are that role's (an assumed-role identity), though
// nothing is enforced. Pods get sessions through EKS Pod Identity.
package sts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"strings"
	"sync"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
)

// Session is a role session's credentials.
type Session struct {
	RoleARN         string
	SessionName     string
	SecretAccessKey string
	SessionToken    string
	Expiration      time.Time
	// Source says who asked: "pod-identity:<cluster>".
	Source string
}

// Credentials are a session with its access key.
type Credentials struct {
	AccessKeyID string
	Session
}

// Sessions are kept in memory: they are short-lived, and clients fetch
// new ones after a restart. A record per credential fetch would flood the
// store's events.
var (
	mu       sync.Mutex
	sessions = map[string]Session{} // by access key ID
)

func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Issue starts a new session for a role, and drops expired ones.
func Issue(roleARN, sessionName, source string, ttl time.Duration) Credentials {
	c := Credentials{
		AccessKeyID: "ASIA" + strings.ToUpper(random(8)),
		Session: Session{
			RoleARN: roleARN, SessionName: sessionName, Source: source,
			SecretAccessKey: random(20), SessionToken: random(64),
			Expiration: time.Now().Add(ttl).UTC().Truncate(time.Second),
		},
	}
	mu.Lock()
	defer mu.Unlock()
	now := time.Now()
	for k, s := range sessions {
		if now.After(s.Expiration) {
			delete(sessions, k)
		}
	}
	sessions[c.AccessKeyID] = c.Session
	return c
}

// Lookup finds the live session of an access key.
func Lookup(accessKey string) (Session, bool) {
	mu.Lock()
	s, ok := sessions[accessKey]
	mu.Unlock()
	return s, ok && time.Now().Before(s.Expiration)
}

// AssumedRoleARN is a session's identity:
// arn:aws:sts::<account>:assumed-role/<role name>/<session name>.
func AssumedRoleARN(id aws.Identity, s Session) string {
	role := s.RoleARN[strings.LastIndex(s.RoleARN, "/")+1:]
	return id.GlobalARN("sts", "assumed-role/"+role+"/"+s.SessionName)
}

type service struct {
	id aws.Identity
}

func New(id aws.Identity) *aws.QueryService {
	s := &service{id: id}
	return &aws.QueryService{
		Name:      "sts",
		Namespace: "https://sts.amazonaws.com/doc/2011-06-15/",
		Codes:     aws.ErrorCodes{InvalidParameter: "ValidationError"},
		Actions: map[string]aws.Action{
			"GetCallerIdentity": s.getCallerIdentity,
		},
	}
}

func (s *service) getCallerIdentity(ctx context.Context, p aws.Params) (any, error) {
	if sess, ok := Lookup(aws.AccessKey(ctx)); ok {
		role := sess.RoleARN[strings.LastIndex(sess.RoleARN, "/")+1:]
		return &getCallerIdentityResult{
			Account: s.id.AccountID,
			Arn:     AssumedRoleARN(s.id, sess),
			UserID:  "AROA" + strings.ToUpper(hex.EncodeToString([]byte(role)))[:min(16, 2*len(role))] + ":" + sess.SessionName,
		}, nil
	}
	return &getCallerIdentityResult{
		Account: s.id.AccountID,
		Arn:     s.id.GlobalARN("iam", "root"),
		UserID:  s.id.AccountID,
	}, nil
}

type getCallerIdentityResult struct {
	XMLName xml.Name `xml:"GetCallerIdentityResult"`
	Account string   `xml:"Account"`
	Arn     string   `xml:"Arn"`
	UserID  string   `xml:"UserId"`
}
