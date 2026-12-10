package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
)

// MeBody describes the current user.
type MeBody struct {
	ID          uint64   `json:"id"`
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name"`
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
	Via         string   `json:"via"`
	CSRFToken   string   `json:"csrf_token,omitempty"`
}

func meOf(p *auth.Principal) MeBody {
	return MeBody{ID: p.UserID, Username: p.Username, DisplayName: p.DisplayName, Roles: p.Roles,
		Permissions: p.PermissionList(), Via: p.Via, CSRFToken: p.CSRFToken}
}

type meOutput struct {
	Body MeBody
}

type loginInput struct {
	Body struct {
		Username string `json:"username" minLength:"1" maxLength:"64"`
		Password string `json:"password" minLength:"1" maxLength:"1024"`
		Code     string `json:"code,omitempty" maxLength:"10" doc:"TOTP code, when the account has two-factor authentication"`
	}
}

type loginOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      MeBody
}

type setupStatusOutput struct {
	Body struct {
		NeedsSetup bool   `json:"needs_setup"`
		Version    string `json:"version"`
	}
}

type setupAdminInput struct {
	Body struct {
		SetupToken  string `json:"setup_token" minLength:"1" doc:"The one-time token written to /var/lib/easyims/setup-token at install time"`
		Username    string `json:"username" minLength:"2" maxLength:"64"`
		DisplayName string `json:"display_name,omitempty" maxLength:"128"`
		Password    string `json:"password" minLength:"12" maxLength:"1024"`
	}
}

func (s *Server) registerSetup() {
	huma.Register(s.api, huma.Operation{OperationID: "getSetupStatus", Method: http.MethodGet, Path: "/setup/status",
		Summary: "Whether first-run setup is required", Tags: []string{"setup"}, Security: []map[string][]string{}},
		func(ctx context.Context, _ *struct{}) (*setupStatusOutput, error) {
			n, err := s.d.Auth.UserCount(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			out := &setupStatusOutput{}
			out.Body.NeedsSetup = n == 0
			out.Body.Version = versionString()
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "createFirstAdmin", Method: http.MethodPost, Path: "/setup/admin",
		Summary: "Create the first administrator using the install-time setup token", Tags: []string{"setup"}, Security: []map[string][]string{}},
		func(ctx context.Context, in *setupAdminInput) (*loginOutput, error) {
			n, err := s.d.Auth.UserCount(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			tok := ""
			if s.d.SetupToken != nil {
				tok = s.d.SetupToken()
			}
			if n > 0 || tok == "" {
				return nil, huma.Error409Conflict("setup has already been completed")
			}
			if subtle.ConstantTimeCompare([]byte(in.Body.SetupToken), []byte(tok)) != 1 {
				s.auditWrite(ctx, audit.Entry{Action: "setup.admin", Result: audit.ResultDenied, Error: "invalid setup token"})
				return nil, huma.Error403Forbidden("invalid setup token")
			}
			u, err := s.d.Auth.CreateUser(ctx, in.Body.Username, in.Body.DisplayName, in.Body.Password, []string{"admin"})
			if err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			if s.d.SetupDone != nil {
				s.d.SetupDone()
			}
			s.auditWrite(ctx, audit.Entry{Actor: audit.Actor{Type: "user", ID: u.ID, Name: u.Username, IP: clientIP(ctx)},
				Action: "setup.admin", TargetType: "user", TargetID: u.Username})
			res, err := s.d.Auth.Login(ctx, in.Body.Username, in.Body.Password, "", clientIP(ctx), "setup")
			if err != nil {
				return nil, s.internal(err)
			}
			return &loginOutput{SetCookie: s.sessionCookie(res.SessionToken, res.ExpiresAt), Body: meOf(res.Principal)}, nil
		})
}

func (s *Server) registerAuth() {
	huma.Register(s.api, huma.Operation{OperationID: "login", Method: http.MethodPost, Path: "/auth/login",
		Summary: "Log in with username, password and (if enabled) a TOTP code", Tags: []string{"auth"}, Security: []map[string][]string{}},
		func(ctx context.Context, in *loginInput) (*loginOutput, error) {
			res, err := s.d.Auth.Login(ctx, in.Body.Username, in.Body.Password, in.Body.Code, clientIP(ctx), "")
			if err != nil {
				entry := audit.Entry{Actor: audit.Actor{Type: "anonymous", Name: in.Body.Username, IP: clientIP(ctx)},
					Action: "auth.login", TargetType: "user", TargetID: in.Body.Username, Result: audit.ResultFailure, Error: err.Error()}
				switch {
				case errors.Is(err, auth.ErrMFARequired):
					return nil, huma.NewError(http.StatusUnauthorized, "mfa_required: "+err.Error())
				case errors.Is(err, auth.ErrRateLimited):
					s.auditWrite(ctx, entry)
					return nil, huma.Error429TooManyRequests(err.Error())
				case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrMFAInvalid),
					errors.Is(err, auth.ErrLocked), errors.Is(err, auth.ErrDisabled):
					s.auditWrite(ctx, entry)
					return nil, huma.Error401Unauthorized(err.Error())
				}
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Actor: audit.Actor{Type: "user", ID: res.Principal.UserID, Name: res.Principal.Username, IP: clientIP(ctx)},
				Action: "auth.login", TargetType: "user", TargetID: res.Principal.Username})
			return &loginOutput{SetCookie: s.sessionCookie(res.SessionToken, res.ExpiresAt), Body: meOf(res.Principal)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "logout", Method: http.MethodPost, Path: "/auth/logout",
		Summary: "End the current session", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, _ *struct{}) (*struct {
			SetCookie http.Cookie `header:"Set-Cookie"`
		}, error) {
			p := principalFrom(ctx)
			if p != nil {
				_ = s.d.Auth.Logout(ctx, p)
				s.auditWrite(ctx, audit.Entry{Action: "auth.logout", TargetType: "user", TargetID: p.Username})
			}
			c := s.sessionCookie("", time.Unix(0, 0))
			c.MaxAge = -1
			return &struct {
				SetCookie http.Cookie `header:"Set-Cookie"`
			}{SetCookie: c}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getMe", Method: http.MethodGet, Path: "/auth/me",
		Summary: "The current user, permissions and CSRF token", Tags: []string{"auth"}},
		func(ctx context.Context, _ *struct{}) (*meOutput, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			return &meOutput{Body: meOf(p)}, nil
		})

	type pwInput struct {
		Body struct {
			Current string `json:"current_password" minLength:"1"`
			New     string `json:"new_password" minLength:"12" maxLength:"1024"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "changeOwnPassword", Method: http.MethodPost, Path: "/auth/password",
		Summary: "Change your own password (ends your other sessions)", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *pwInput) (*struct{}, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			ok, err := s.d.Auth.VerifyUserPassword(ctx, p.UserID, in.Body.Current)
			if err != nil {
				return nil, s.internal(err)
			}
			if !ok {
				s.auditWrite(ctx, audit.Entry{Action: "auth.password_change", TargetType: "user", TargetID: p.Username, Result: audit.ResultFailure, Error: "wrong current password"})
				return nil, huma.Error403Forbidden("current password is incorrect")
			}
			if err := s.d.Auth.SetPassword(ctx, p.UserID, in.Body.New, p.SessionHash); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "auth.password_change", TargetType: "user", TargetID: p.Username})
			return nil, nil
		})

	type totpBeginOutput struct {
		Body *auth.TOTPEnrollment
	}
	huma.Register(s.api, huma.Operation{OperationID: "beginTOTP", Method: http.MethodPost, Path: "/auth/totp/begin",
		Summary: "Start two-factor enrolment (returns a secret and otpauth URL)", Tags: []string{"auth"}},
		func(ctx context.Context, _ *struct{}) (*totpBeginOutput, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			if p.Via != "session" {
				return nil, huma.Error403Forbidden("two-factor enrolment needs an interactive session")
			}
			en, err := s.d.Auth.BeginTOTP(p.Username)
			if err != nil {
				return nil, s.internal(err)
			}
			return &totpBeginOutput{Body: en}, nil
		})

	type totpConfirmInput struct {
		Body struct {
			Secret string `json:"secret" minLength:"16"`
			Code   string `json:"code" minLength:"6" maxLength:"8"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "confirmTOTP", Method: http.MethodPost, Path: "/auth/totp/confirm",
		Summary: "Confirm two-factor enrolment with a code", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *totpConfirmInput) (*struct{}, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			if err := s.d.Auth.ConfirmTOTP(ctx, p.UserID, in.Body.Secret, in.Body.Code); err != nil {
				if errors.Is(err, auth.ErrMFAInvalid) {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "auth.totp_enable", TargetType: "user", TargetID: p.Username})
			return nil, nil
		})

	type totpDisableInput struct {
		Body struct {
			Password string `json:"password" minLength:"1"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "disableTOTP", Method: http.MethodPost, Path: "/auth/totp/disable",
		Summary: "Turn off two-factor authentication (re-enter your password)", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *totpDisableInput) (*struct{}, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			ok, err := s.d.Auth.VerifyUserPassword(ctx, p.UserID, in.Body.Password)
			if err != nil {
				return nil, s.internal(err)
			}
			if !ok {
				return nil, huma.Error403Forbidden("password is incorrect")
			}
			if err := s.d.Auth.DisableTOTP(ctx, p.UserID); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "auth.totp_disable", TargetType: "user", TargetID: p.Username})
			return nil, nil
		})
}
