package aws

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go/aws"             //nolint:staticcheck // the analyzer still uses aws-sdk-go v1
	"github.com/aws/aws-sdk-go/aws/credentials" //nolint:staticcheck // the analyzer still uses aws-sdk-go v1
	"github.com/aws/aws-sdk-go/aws/session"     //nolint:staticcheck // the analyzer still uses aws-sdk-go v1
	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetKubeconfigPath(t *testing.T) {
	t.Run("uses explicit kubeconfig from viper when set", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		explicit := filepath.Join("custom", "kubeconfig")
		viper.Set("kubeconfig", explicit)

		got, err := getKubeconfigPath()

		require.NoError(t, err)
		assert.Equal(t, explicit, got)
	})

	t.Run("falls back to the user home dir kubeconfig", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)

		home, err := os.UserHomeDir()
		require.NoError(t, err)

		got, err := getKubeconfigPath()

		require.NoError(t, err)
		assert.Equal(t, filepath.Join(home, ".kube", "config"), got)
		// The fallback must resolve against the user's home directory rather
		// than collapsing to a relative ".kube/config", which is what happened
		// on Windows where the HOME environment variable is typically unset.
		assert.True(t, filepath.IsAbs(got))
	})
}

func TestEKSAnalyzerUsesSelectedContext(t *testing.T) {
	kubeconfig := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(kubeconfig, []byte(`apiVersion: v1
kind: Config
current-context: arn:aws:eks:eu-west-1:111122223333:cluster/staging
contexts:
- name: arn:aws:eks:eu-west-1:111122223333:cluster/staging
  context: {cluster: staging, user: staging}
- name: arn:aws:eks:eu-west-1:111122223333:cluster/production
  context: {cluster: production, user: production}
`), 0o600))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/clusters" {
			_, _ = fmt.Fprint(w, `{"clusters":["staging","production"]}`)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/clusters/")
		_, _ = fmt.Fprintf(w, `{"cluster":{"name":%q,"health":{"issues":[{"code":"AccessDenied","message":"issue in %s"}]}}}`, name, name)
	}))
	defer server.Close()
	sess, err := session.NewSession(&aws.Config{
		Endpoint:    aws.String(server.URL),
		Region:      aws.String("eu-west-1"),
		Credentials: credentials.NewStaticCredentials("id", "secret", ""),
	})
	require.NoError(t, err)

	for _, tt := range []struct{ name, kubecontext, want string }{
		{"current context by default", "", "issue in staging"},
		{"context from --kubecontext", "arn:aws:eks:eu-west-1:111122223333:cluster/production", "issue in production"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.Set("kubeconfig", kubeconfig)
			viper.Set("kubecontext", tt.kubecontext)

			results, err := (&EKSAnalyzer{session: sess}).Analyze(common.Analyzer{})

			require.NoError(t, err)
			require.Len(t, results, 1)
			require.Contains(t, results[0].Error[0].Text, tt.want)
		})
	}
}
