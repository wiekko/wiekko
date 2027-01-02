// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"wiekko.net/internal/auth"
	"wiekko.net/internal/model"
	"wiekko.net/internal/store"
)

const (
	// ExternalFlowTTL bounds a trip to the external provider, and after it the
	// time to choose a username.
	ExternalFlowTTL = 15 * time.Minute
	// ConfirmationTTL is how long a fresh sign-in at the provider stands in for
	// the password of users who have none.
	ConfirmationTTL = 5 * time.Minute
	// authTimeLeeway allows for clocks that differ a little between the
	// provider and this server.
	authTimeLeeway = time.Minute

	// Trips one client address may start within externalStartWindow. Starting
	// one is free of any check, and each leaves a row behind for a while.
	externalStartsPerAddress = 100
	externalStartWindow      = 15 * time.Minute
)

// Audit actions for connections to the external provider (FR-184); the entity
// is the user.
const (
	AuditActionConnectProvider    = "connect_provider"
	AuditActionDisconnectProvider = "disconnect_provider"
)

// Errors of the sign-in through the external provider. Their messages are
// shown to the person signing in.
var (
	ErrExternalDisabled         = errors.New("signing in through an external provider is not set up on this server")
	ErrExternalExpired          = errors.New("this sign-in has expired, was already used or was started in another browser; please start again")
	ErrExternalCancelled        = errors.New("the sign-in was cancelled at the provider")
	ErrExternalUnknownUser      = errors.New("no account here is connected to the one you signed in with; if you have an account, sign in with your password and connect it on your profile page, otherwise ask for an invitation")
	ErrExternalInactive         = errors.New("your account is locked or still has to be approved by an administrator")
	ErrExternalTaken            = errors.New("the account you signed in with at the provider is already connected to another user")
	ErrExternalHasAccount       = errors.New("you already have an account connected to this sign-in, so the invitation was not used; sign in with it instead")
	ErrExternalAlreadyConnected = errors.New("your account is already connected; disconnect it first to connect another one")
	ErrExternalNotConnected     = errors.New("your account is not connected to the sign-in provider")
	ErrExternalOnlyWayIn        = errors.New("this is your only way to sign in; set a password first")
	ErrExternalOtherPerson      = errors.New("you signed in at the provider with a different account than the connected one")
	ErrExternalNotFresh         = errors.New("the provider did not confirm that you have just signed in again, so this cannot replace your password")
	// ErrSessionRequired is returned to requests made with an access token for
	// what only a browser session can do.
	ErrSessionRequired = errors.New("this needs a browser session, not an access token")
	// ErrConfirmationRequired is returned to users without a password where
	// others enter theirs.
	ErrConfirmationRequired = errors.New("confirm that it is you by signing in at your sign-in provider again")
)

// ExternalAuthService signs people in through an external provider next to
// the built-in password sign-in, and connects accounts to it (FR-184).
//
// A person is recognised by the provider's issuer and their subject identifier
// there, never by an email address or a username: whoever can choose those at
// the provider could otherwise take over accounts.
type ExternalAuthService struct {
	tx       store.Transactor
	external store.ExternalStore
	users    store.UserStore
	sessions store.SessionStore
	settings store.SettingStore
	builtin  auth.Provider
	auth     *AuthService
	accounts *UserService
	limiter  *attemptLimiter

	// provider is nil if none is configured.
	provider auth.ExternalProvider
	// secondFactor: a sign-in at the provider counts as a second factor.
	secondFactor bool
}

// UseProvider sets the provider; call it before serving requests.
func (s *ExternalAuthService) UseProvider(p auth.ExternalProvider) { s.provider = p }

// Enabled reports whether users can sign in through a provider.
func (s *ExternalAuthService) Enabled() bool { return s != nil && s.provider != nil }

// Name is what the provider is called; empty without one.
func (s *ExternalAuthService) Name() string {
	if !s.Enabled() {
		return ""
	}
	return s.provider.Name()
}

// SecondFactor reports whether a sign-in at the provider counts as a second
// factor.
func (s *ExternalAuthService) SecondFactor() bool { return s.Enabled() && s.secondFactor }

// ExternalStart says what a trip to the provider is for.
type ExternalStart struct {
	Purpose string // one of model.ExternalFlow…, except …Register
	// InvitationToken is the raw token of the invitation to accept.
	InvitationToken string
	// User and Password: who connects or confirms, from a web session.
	User     *model.User
	Password string
	// ReturnTo is a local path to show after confirming.
	ReturnTo string
	ClientIP string
}

// ExternalTrip is a trip to the provider that is ready to begin.
type ExternalTrip struct {
	// URL is where to send the browser.
	URL string
	// Token belongs in a cookie; whoever returns without it is refused.
	Token string
}

// Begin prepares a trip to the provider.
func (s *ExternalAuthService) Begin(ctx context.Context, in ExternalStart) (*ExternalTrip, error) {
	if !s.Enabled() {
		return nil, ErrExternalDisabled
	}
	if in.ClientIP != "" {
		key := limiterIP(in.ClientIP)
		if err := s.limiter.check(key); err != nil {
			return nil, err
		}
		s.limiter.add(key)
	}
	flow := &model.ExternalFlow{Purpose: in.Purpose, ReturnTo: in.ReturnTo}
	switch in.Purpose {
	case model.ExternalFlowLogin:
	case model.ExternalFlowInvite:
		if _, err := s.accounts.usableInvitation(ctx, in.InvitationToken); err != nil {
			return nil, err
		}
		flow.InvitationHash = hashPATToken(in.InvitationToken)
	case model.ExternalFlowConnect, model.ExternalFlowConfirm:
		sessionID := auth.SessionIDFromContext(ctx)
		if in.User == nil || sessionID == "" {
			return nil, ErrSessionRequired
		}
		flow.UserID, flow.SessionKey = in.User.ID, store.SessionKey(sessionID)
		connected, err := s.Connection(ctx, in.User)
		if err != nil {
			return nil, err
		}
		if in.Purpose == model.ExternalFlowConfirm {
			if connected == nil {
				return nil, ErrExternalNotConnected
			}
			break
		}
		if connected != nil {
			return nil, ErrExternalAlreadyConnected
		}
		// A connection is a lasting way into the account, so a session alone
		// (an unlocked laptop) must not be enough to make one.
		if err := confirmIdentity(ctx, s.builtin, s.sessions, in.User, in.Password); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown purpose %q", in.Purpose)
	}

	token, err := s.createFlow(ctx, flow)
	if err != nil {
		return nil, err
	}
	url, err := s.provider.AuthURL(ctx, externalRequest(token, flow.Purpose))
	if err != nil {
		_, _ = s.external.DeleteFlow(ctx, flow.ID)
		return nil, err
	}
	return &ExternalTrip{URL: url, Token: token}, nil
}

// createFlow stores flow under a new token.
func (s *ExternalAuthService) createFlow(ctx context.Context, flow *model.ExternalFlow) (string, error) {
	token, err := generateToken(sessionTokenBytes)
	if err != nil {
		return "", fmt.Errorf("generate sign-in token: %w", err)
	}
	now := time.Now().UTC()
	flow.ID = hashPATToken(token)
	flow.CreatedAt = store.FormatTimestamp(now.Truncate(time.Second))
	flow.ExpiresAt = store.FormatTimestamp(now.Truncate(time.Second).Add(ExternalFlowTTL))
	if err := s.external.CreateFlow(ctx, flow); err != nil {
		return "", err
	}
	return token, nil
}

// externalRequest derives the secrets of a trip from the token in the
// browser's cookie. The database has only the token's hash, from which none of
// them follow.
func externalRequest(token, purpose string) auth.ExternalRequest {
	derive := func(label string) string {
		sum := sha256.Sum256([]byte("wiekko-external:" + label + ":" + token))
		return base64.RawURLEncoding.EncodeToString(sum[:])
	}
	return auth.ExternalRequest{
		State:    derive("state"),
		Nonce:    derive("nonce"),
		Verifier: derive("verifier"),
		Fresh:    purpose == model.ExternalFlowConfirm,
	}
}

// ExternalAnswer is what the browser brought back from the provider.
type ExternalAnswer struct {
	State  string
	Code   string
	Error  string
	Issuer string // RFC 9207; empty if the provider does not send it
}

// ExternalResult says how a trip ended. Purpose is set as soon as the trip is
// known, also next to an error, so that the page can offer a way on.
type ExternalResult struct {
	Purpose string
	// Login is set after a sign-in: a session, or a pending second step.
	Login *LoginResult
	// RegisterToken is set for a person without an account who may create one:
	// it replaces the token in the cookie.
	RegisterToken string
	ReturnTo      string
}

// externalPerson is what is kept about a person who still has to choose a
// username.
type externalPerson struct {
	Issuer      string `json:"issuer"`
	Subject     string `json:"subject"`
	Username    string `json:"username,omitempty"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
}

// Finish ends a trip: it checks the provider's answer and does what the trip
// was for. Each trip can be finished once.
func (s *ExternalAuthService) Finish(ctx context.Context, token string, answer ExternalAnswer, ip, userAgent string) (*ExternalResult, error) {
	res := &ExternalResult{}
	if !s.Enabled() {
		return res, ErrExternalDisabled
	}
	flow, err := s.flow(ctx, token)
	if err != nil {
		return res, err
	}
	if flow.Purpose == model.ExternalFlowRegister {
		return res, ErrExternalExpired
	}
	req := externalRequest(token, flow.Purpose)
	// Checked before the trip is used up: a link from elsewhere must not be
	// able to end it.
	if subtle.ConstantTimeCompare([]byte(answer.State), []byte(req.State)) != 1 {
		return res, ErrExternalExpired
	}
	res.Purpose, res.ReturnTo = flow.Purpose, flow.ReturnTo
	if ok, err := s.external.DeleteFlow(ctx, flow.ID); err != nil {
		return res, err
	} else if !ok {
		return res, ErrExternalExpired
	}
	if answer.Issuer != "" && answer.Issuer != s.provider.Issuer() {
		return res, fmt.Errorf("%w: wrong issuer", auth.ErrProviderAnswer)
	}
	switch {
	case answer.Error == "access_denied":
		return res, ErrExternalCancelled
	case answer.Error != "":
		return res, fmt.Errorf("%w: sign-in refused (%s)", auth.ErrProviderAnswer, knownAuthError(answer.Error))
	case answer.Code == "":
		return res, fmt.Errorf("%w: no code", auth.ErrProviderAnswer)
	}
	person, err := s.provider.Exchange(ctx, answer.Code, req)
	if err != nil {
		return res, err
	}

	switch flow.Purpose {
	case model.ExternalFlowConnect:
		return res, s.connect(ctx, flow, person)
	case model.ExternalFlowConfirm:
		return res, s.confirm(ctx, flow, person)
	}

	known, err := s.external.GetIdentity(ctx, s.provider.Issuer(), person.Subject)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return res, fmt.Errorf("look up connection: %w", err)
	}
	if known != nil {
		if flow.Purpose == model.ExternalFlowInvite {
			return res, ErrExternalHasAccount
		}
		user, err := s.users.GetByID(ctx, known.UserID)
		if err != nil {
			return res, fmt.Errorf("fetch user: %w", err)
		}
		res.Login, err = s.signIn(ctx, user, ip, userAgent)
		return res, err
	}
	if flow.Purpose == model.ExternalFlowLogin {
		if open, err := s.settings.Get(ctx, "self_registration_enabled"); err != nil || open != "true" {
			return res, ErrExternalUnknownUser
		}
	}
	payload, err := json.Marshal(externalPerson{
		Issuer: s.provider.Issuer(), Subject: person.Subject,
		Username: person.Username, Email: person.Email, DisplayName: person.DisplayName,
	})
	if err != nil {
		return res, err
	}
	res.RegisterToken, err = s.createFlow(ctx, &model.ExternalFlow{
		Purpose: model.ExternalFlowRegister, InvitationHash: flow.InvitationHash, Payload: string(payload),
	})
	return res, err
}

// authErrors are the OAuth 2.0 and OpenID Connect error codes that may be
// logged; the parameter itself is anybody's text.
var authErrors = map[string]bool{
	"invalid_request": true, "unauthorized_client": true, "unsupported_response_type": true,
	"invalid_scope": true, "server_error": true, "temporarily_unavailable": true,
	"interaction_required": true, "login_required": true, "consent_required": true,
	"account_selection_required": true,
}

func knownAuthError(code string) string {
	if authErrors[code] {
		return code
	}
	return "no known error code"
}

// flow returns the unexpired trip behind token.
func (s *ExternalAuthService) flow(ctx context.Context, token string) (*model.ExternalFlow, error) {
	// As long as the tokens createFlow makes.
	if _, err := hex.DecodeString(token); err != nil || len(token) != 2*sessionTokenBytes {
		return nil, ErrExternalExpired
	}
	f, err := s.external.GetFlow(ctx, hashPATToken(token))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrExternalExpired
	}
	return f, err
}

// signIn opens a session for a user the provider vouches for, or asks for the
// second factor first.
func (s *ExternalAuthService) signIn(ctx context.Context, user *model.User, ip, userAgent string) (*LoginResult, error) {
	if user.Status != model.UserStatusActive {
		return nil, ErrExternalInactive
	}
	if user.TOTPEnabled && !s.secondFactor {
		return s.auth.createChallenge(ctx, user, ip, userAgent)
	}
	return s.auth.openSession(ctx, user, ip, userAgent, true)
}

func lockExternal(issuer string) string { return "external:" + issuer }

func (s *ExternalAuthService) connect(ctx context.Context, flow *model.ExternalFlow, person *auth.ExternalIdentity) error {
	return inTx(ctx, s.tx, func(ctx context.Context) error {
		if err := lock(ctx, s.tx, lockExternal(s.provider.Issuer())); err != nil {
			return err
		}
		// Signed out or locked in the meantime?
		if live, err := s.sessions.IsLive(ctx, flow.SessionKey, flow.UserID); err != nil {
			return err
		} else if !live {
			return ErrExternalExpired
		}
		user, err := s.users.GetByID(ctx, flow.UserID)
		if err != nil {
			return err
		}
		if user.Status != model.UserStatusActive {
			return ErrExternalInactive
		}
		if c, err := s.Connection(ctx, user); err != nil {
			return err
		} else if c != nil {
			return ErrExternalAlreadyConnected
		}
		return s.accounts.createConnection(ctx, user.ID, &ExternalIdentityInput{Issuer: s.provider.Issuer(), Subject: person.Subject})
	})
}

func (s *ExternalAuthService) confirm(ctx context.Context, flow *model.ExternalFlow, person *auth.ExternalIdentity) error {
	user := &model.User{ID: flow.UserID}
	connected, err := s.Connection(ctx, user)
	if err != nil {
		return err
	}
	if connected == nil {
		return ErrExternalNotConnected
	}
	if connected.Subject != person.Subject {
		return ErrExternalOtherPerson
	}
	// The provider may have answered from a session it already had. That says
	// nothing about who sits at the browser now.
	started, err := time.Parse(time.RFC3339Nano, flow.CreatedAt)
	if err != nil {
		return err
	}
	if person.AuthTime.Before(started.Add(-authTimeLeeway)) {
		return ErrExternalNotFresh
	}
	ok, err := s.sessions.SetConfirmed(ctx, flow.SessionKey, flow.UserID, store.FormatTimestamp(time.Now().UTC().Truncate(time.Second)))
	if err != nil {
		return err
	}
	if !ok {
		return ErrExternalExpired
	}
	return nil
}

// Connection returns the user's connection to the configured provider, or nil.
func (s *ExternalAuthService) Connection(ctx context.Context, user *model.User) (*model.ExternalIdentity, error) {
	if !s.Enabled() {
		return nil, nil
	}
	c, err := s.external.GetIdentityByUser(ctx, user.ID, s.provider.Issuer())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up connection: %w", err)
	}
	return c, nil
}

// ConnectedUsers returns the IDs of all users connected to the provider.
func (s *ExternalAuthService) ConnectedUsers(ctx context.Context) (map[string]bool, error) {
	if !s.Enabled() {
		return nil, nil
	}
	ids, err := s.external.ListUserIDs(ctx, s.provider.Issuer())
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// Confirmed reports whether the request's session has been confirmed at the
// provider recently enough to stand in for a password.
func (s *ExternalAuthService) Confirmed(ctx context.Context, user *model.User) bool {
	return s != nil && confirmedByProvider(ctx, s.sessions, user) == nil
}

// Disconnect removes the user's connection. It is refused while it is the only
// way to sign in.
func (s *ExternalAuthService) Disconnect(ctx context.Context, userID string) error {
	if !s.Enabled() {
		return ErrExternalDisabled
	}
	return inTx(ctx, s.tx, func(ctx context.Context) error {
		if err := lock(ctx, s.tx, lockExternal(s.provider.Issuer())); err != nil {
			return err
		}
		user, err := s.users.GetByID(ctx, userID)
		if err != nil {
			return err
		}
		c, err := s.Connection(ctx, user)
		if err != nil {
			return err
		}
		if c == nil {
			return ErrExternalNotConnected
		}
		if !user.HasPassword() {
			return ErrExternalOnlyWayIn
		}
		if err := s.external.DeleteIdentity(ctx, c.ID); err != nil {
			return err
		}
		return s.accounts.auditUser(ctx, userID, AuditActionDisconnectProvider)
	})
}

// ExternalRegistration describes an account about to be created, for the form
// that asks for the username.
type ExternalRegistration struct {
	// Username, Email and DisplayName are suggestions from the provider. With
	// an invitation to an address, Email is that address and fixed.
	Username    string
	Email       string
	DisplayName string
	// Invitation is nil for self-registration.
	Invitation *InvitationDetails
}

// Registration returns the sign-up waiting behind token.
func (s *ExternalAuthService) Registration(ctx context.Context, token string) (*ExternalRegistration, error) {
	flow, person, err := s.registration(ctx, token)
	if err != nil {
		return nil, err
	}
	reg := &ExternalRegistration{Username: suggestUsername(person), Email: person.Email, DisplayName: person.DisplayName}
	if flow.InvitationHash != "" {
		if reg.Invitation, err = s.accounts.lookupInvitation(ctx, flow.InvitationHash); err != nil {
			return nil, err
		}
		if reg.Invitation.Email != "" {
			reg.Email = reg.Invitation.Email
		}
	}
	return reg, nil
}

func (s *ExternalAuthService) registration(ctx context.Context, token string) (*model.ExternalFlow, *externalPerson, error) {
	if !s.Enabled() {
		return nil, nil, ErrExternalDisabled
	}
	flow, err := s.flow(ctx, token)
	if err != nil {
		return nil, nil, err
	}
	var person externalPerson
	if flow.Purpose != model.ExternalFlowRegister || json.Unmarshal([]byte(flow.Payload), &person) != nil ||
		person.Subject == "" || person.Issuer != s.provider.Issuer() {
		return nil, nil, ErrExternalExpired
	}
	return flow, &person, nil
}

// suggestUsername picks a suggestion from what the provider sent. Some
// providers use email addresses as usernames, and others (Dex, for one) send
// no username at all. Usernames are public and email addresses are stored
// encrypted, so only the part before the @ is ever suggested.
func suggestUsername(person *externalPerson) string {
	for _, name := range []string{person.Username, person.Email} {
		name, _, _ = strings.Cut(name, "@")
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return ""
}

// Register creates the account behind token, without a password, and signs the
// person in. Login is nil for an account that has to be approved first.
func (s *ExternalAuthService) Register(ctx context.Context, token string, input RegisterInput, ip, userAgent string) (*model.User, *LoginResult, error) {
	flow, person, err := s.registration(ctx, token)
	if err != nil {
		return nil, nil, err
	}
	input.Password = ""
	input.External = &ExternalIdentityInput{Issuer: person.Issuer, Subject: person.Subject}
	var user *model.User
	if flow.InvitationHash != "" {
		user, err = s.accounts.acceptInvitation(ctx, flow.InvitationHash, input)
	} else {
		user, err = s.accounts.Register(ctx, input)
	}
	if err != nil {
		return nil, nil, err
	}
	_, _ = s.external.DeleteFlow(ctx, flow.ID)
	if user.Status != model.UserStatusActive {
		return user, nil, nil
	}
	login, err := s.signIn(ctx, user, ip, userAgent)
	return user, login, err
}

// ExternalIdentityInput is a person the external provider has vouched for. Only
// ExternalAuthService may make one.
type ExternalIdentityInput struct {
	Issuer  string
	Subject string
}

// createConnection connects a user to a person at the provider and records it.
// Call it in a transaction.
func (s *UserService) createConnection(ctx context.Context, userID string, in *ExternalIdentityInput) error {
	// Held until the transaction ends, so that one person cannot be connected
	// twice at the same time.
	if err := lock(ctx, s.tx, lockExternal(in.Issuer)); err != nil {
		return err
	}
	if _, err := s.external.GetIdentity(ctx, in.Issuer, in.Subject); err == nil {
		return ErrExternalTaken
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("look up connection: %w", err)
	}
	if err := s.external.CreateIdentity(ctx, &model.ExternalIdentity{
		ID: uuid.NewString(), UserID: userID, Issuer: in.Issuer, Subject: in.Subject,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		return err
	}
	return s.auditUser(ctx, userID, AuditActionConnectProvider)
}

// auditUser records something users did to their own account.
func (s *UserService) auditUser(ctx context.Context, userID, action string) error {
	return s.audit.Create(ctx, &model.AuditEntry{
		ID: uuid.NewString(), EntityType: AuditEntityUser, EntityID: userID,
		UserID: userID, Action: action, CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

// confirmIdentity makes sure that it is really the user who asks for something
// sensitive: a session alone could be somebody at an unlocked laptop. Users
// with a password enter it. Those without one, who sign in through the external
// provider only, must have signed in there again just now.
func confirmIdentity(ctx context.Context, provider auth.Provider, sessions store.SessionStore, user *model.User, password string) error {
	if provider == nil || !provider.SupportsPasswordChange() {
		return nil
	}
	if !user.HasPassword() {
		return confirmedByProvider(ctx, sessions, user)
	}
	if password == "" {
		return ErrPasswordRequired
	}
	if err := provider.VerifyPassword(password, user.PasswordHash); err != nil {
		return ErrIncorrectPassword
	}
	return nil
}

func confirmedByProvider(ctx context.Context, sessions store.SessionStore, user *model.User) error {
	id := auth.SessionIDFromContext(ctx)
	if id == "" || sessions == nil {
		return ErrConfirmationRequired
	}
	session, err := sessions.GetByID(ctx, id)
	if err != nil || session.UserID != user.ID || session.ConfirmedAt == "" {
		return ErrConfirmationRequired
	}
	at, err := time.Parse(time.RFC3339Nano, session.ConfirmedAt)
	if err != nil || time.Since(at) > ConfirmationTTL {
		return ErrConfirmationRequired
	}
	return nil
}
