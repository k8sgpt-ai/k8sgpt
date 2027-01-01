package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestLogInterceptorLevel(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		level   zapcore.Level
		message string
	}{
		{
			name:    "success",
			level:   zapcore.InfoLevel,
			message: "request completed",
		},
		{
			name:    "gRPC status error",
			err:     status.Error(codes.InvalidArgument, "bad request"),
			level:   zapcore.ErrorLevel,
			message: "request failed. rpc error: code = InvalidArgument desc = bad request",
		},
		{
			name:    "plain error",
			err:     errors.New("no kubeconfig"),
			level:   zapcore.ErrorLevel,
			message: "request failed. no kubeconfig",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			core, logs := observer.New(zapcore.InfoLevel)
			handler := func(context.Context, interface{}) (interface{}, error) {
				return nil, tt.err
			}

			_, err := LogInterceptor(zap.New(core))(context.Background(), nil, &grpc.UnaryServerInfo{}, handler)

			require.Equal(t, tt.err, err)
			require.Equal(t, 1, logs.Len())
			require.Equal(t, tt.level, logs.All()[0].Level)
			require.Equal(t, tt.message, logs.All()[0].Message)
		})
	}
}
