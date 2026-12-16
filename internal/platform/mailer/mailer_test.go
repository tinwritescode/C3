package mailer_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tinwritescode/C3/internal/config"
	"github.com/tinwritescode/C3/internal/platform/mailer"
)

func TestNewFromConfigAndAdapters(t *testing.T) {
	ctx := context.Background()

	t.Run("defaults to LogSender", func(t *testing.T) {
		sender, err := mailer.NewFromConfig(config.Config{MailerProvider: "log"}, zap.NewNop())
		require.NoError(t, err)
		require.NoError(t, sender.Send(ctx, mailer.Message{
			To:       "alice@example.com",
			Subject:  "Sign in to C3",
			TextBody: "Your code is 123456",
		}))
		require.Error(t, sender.Send(ctx, mailer.Message{To: ""}))
	})

	t.Run("rejects unknown provider", func(t *testing.T) {
		_, err := mailer.NewFromConfig(config.Config{MailerProvider: "pigeon"}, zap.NewNop())
		require.Error(t, err)
	})

	t.Run("ResendSender posts JSON with bearer key", func(t *testing.T) {
		var gotAuth string
		var gotPayload map[string]any
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			require.NoError(t, json.NewDecoder(r.Body).Decode(&gotPayload))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"em_123"}`))
		}))
		defer ts.Close()

		sender, err := mailer.NewResendSender("re_test_key", "C3 <no-reply@c3.dev>", ts.Client())
		require.NoError(t, err)
		sender.WithEndpoint(ts.URL)

		require.NoError(t, sender.Send(ctx, mailer.Message{
			To:       "bob@example.com",
			Subject:  "Your C3 Login Code",
			TextBody: "Code: 654321",
		}))
		assert.Equal(t, "Bearer re_test_key", gotAuth)
		assert.Equal(t, "C3 <no-reply@c3.dev>", gotPayload["from"])
		assert.Equal(t, []any{"bob@example.com"}, gotPayload["to"])
	})

	t.Run("ResendSender surfaces non-2xx API errors", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"invalid api key"}`))
		}))
		defer ts.Close()

		sender, err := mailer.NewResendSender("bad_key", "C3 <no-reply@c3.dev>", ts.Client())
		require.NoError(t, err)
		sender.WithEndpoint(ts.URL)
		require.Error(t, sender.Send(ctx, mailer.Message{To: "bob@example.com", Subject: "Hi", TextBody: "Test"}))
	})

	t.Run("SMTPSender validates required config", func(t *testing.T) {
		_, err := mailer.NewSMTPSender(mailer.SMTPConfig{From: "C3 <no-reply@c3.dev>"})
		require.Error(t, err)

		_, err = mailer.NewSMTPSender(mailer.SMTPConfig{Host: "smtp.example.com", From: "not-an-email"})
		require.Error(t, err)
	})
}
