// Package sts serves STS: the caller's identity, and role sessions. A
// session is a record of temporary credentials for a role; requests signed
// with its access key are that role's (an assumed-role identity), though
// nothing is enforced. Pods get sessions through EKS Pod Identity.
package sts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// KindSession is a role session, keyed by its access key ID.
const KindSession = "sts-session"

// Session is a role session's credentials.
type Session struct {
	RoleARN         string    `json:"roleArn"`
	SessionName     string    `json:"sessionName"`
	SecretAccessKey string    `json:"secretAccessKey"`
	SessionToken    string    `json:"sessionToken"`
	Expiration      time.Time `json:"expiration"`
	// Source says who asked: "AssumeRole" or "pod-identity:<cluster>".
	Source string `json:"source"`
}

// Credentials are a session with its access key.
type Credentials struct {
	AccessKeyID string
	Session
}

func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Issue records a new session for a role, and drops expired ones.
func Issue(st *store.Store, roleARN, sessionName, source string, ttl time.Duration) (Credentials, error) {
	expire(st)
	c := Credentials{
		AccessKeyID: "ASIA" + strings.ToUpper(random(8)),
		Session: Session{
			RoleARN: roleARN, SessionName: sessionName, Source: source,
			SecretAccessKey: random(20), SessionToken: random(64),
			Expiration: time.Now().Add(ttl).UTC().Truncate(time.Second),
		},
	}
	_, err := st.Create(KindSession, c.AccessKeyID, "", c.Session, nil)
	return c, err
}

func expire(st *store.Store) {
	objs, _ := st.List(KindSession)
	for _, o := range objs {
		var s Session
		o.DecodeSpec(&s)
		if time.Now().After(s.Expiration) {
			st.Remove(o.Kind, o.ID)
		}
	}
}

// Lookup finds the live session of an access key.
func Lookup(st *store.Store, accessKey string) (Session, bool) {
	if !strings.HasPrefix(accessKey, "ASIA") {
		return Session{}, false
	}
	o, err := st.Get(KindSession, accessKey)
	if err != nil {
		return Session{}, false
	}
	var s Session
	o.DecodeSpec(&s)
	return s, time.Now().Before(s.Expiration)
}

// AssumedRoleARN is a session's identity:
// arn:aws:sts::<account>:assumed-role/<role name>/<session name>.
func AssumedRoleARN(id aws.Identity, s Session) string {
	role := s.RoleARN[strings.LastIndex(s.RoleARN, "/")+1:]
	return id.GlobalARN("sts", "assumed-role/"+role+"/"+s.SessionName)
}

var (
	roleARNRE     = regexp.MustCompile(`^arn:aws[a-z-]*:iam::\d{12}:role/[\w+=,.@/-]+$`)
	sessionNameRE = regexp.MustCompile(`^[\w+=,.@-]{2,64}$`)
)

type service struct {
	id    aws.Identity
	store *store.Store
}

func New(id aws.Identity, st *store.Store) *aws.QueryService {
	s := &service{id: id, store: st}
	return &aws.QueryService{
		Name:      "sts",
		Namespace: "https://sts.amazonaws.com/doc/2011-06-15/",
		Codes:     aws.ErrorCodes{InvalidParameter: "ValidationError"},
		Actions: map[string]aws.Action{
			"GetCallerIdentity": s.getCallerIdentity,
			"AssumeRole":        s.assumeRole,
		},
	}
}

func (s *service) getCallerIdentity(ctx context.Context, p aws.Params) (any, error) {
	if sess, ok := Lookup(s.store, aws.AccessKey(ctx)); ok {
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

type assumeRoleResult struct {
	XMLName     xml.Name `xml:"AssumeRoleResult"`
	Credentials struct {
		AccessKeyID     string `xml:"AccessKeyId"`
		SecretAccessKey string `xml:"SecretAccessKey"`
		SessionToken    string `xml:"SessionToken"`
		Expiration      string `xml:"Expiration"`
	} `xml:"Credentials"`
	AssumedRoleUser struct {
		AssumedRoleID string `xml:"AssumedRoleId"`
		Arn           string `xml:"Arn"`
	} `xml:"AssumedRoleUser"`
}

func (s *service) assumeRole(ctx context.Context, p aws.Params) (any, error) {
	roleARN, sessionName := p.String("RoleArn"), p.String("RoleSessionName")
	if !roleARNRE.MatchString(roleARN) {
		return nil, &aws.Error{Code: "ValidationError", Status: http.StatusBadRequest, Message: fmt.Sprintf("RoleArn %q is not a role ARN", roleARN)}
	}
	if !sessionNameRE.MatchString(sessionName) {
		return nil, &aws.Error{Code: "ValidationError", Status: http.StatusBadRequest, Message: "RoleSessionName must be 2 to 64 of [\\w+=,.@-]"}
	}
	ttl := time.Duration(p.Int("DurationSeconds", 3600)) * time.Second
	if ttl < 15*time.Minute || ttl > 12*time.Hour {
		return nil, &aws.Error{Code: "ValidationError", Status: http.StatusBadRequest, Message: "DurationSeconds must be 900 to 43200"}
	}
	c, err := Issue(s.store, roleARN, sessionName, "AssumeRole", ttl)
	if err != nil {
		return nil, err
	}
	res := &assumeRoleResult{}
	res.Credentials.AccessKeyID = c.AccessKeyID
	res.Credentials.SecretAccessKey = c.SecretAccessKey
	res.Credentials.SessionToken = c.SessionToken
	res.Credentials.Expiration = c.Expiration.Format(time.RFC3339)
	res.AssumedRoleUser.Arn = AssumedRoleARN(s.id, c.Session)
	res.AssumedRoleUser.AssumedRoleID = c.AccessKeyID + ":" + sessionName
	return res, nil
}
