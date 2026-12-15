// Package logger configures Uber's zap structured logger behind a minimal factory.
package logger

import (
	"fmt"

	"go.uber.org/zap"
)

// New returns a production JSON logger when isProd is true, or a human-friendly
// development logger otherwise.
func New(isProd bool) (*zap.Logger, error) {
	var (
		log *zap.Logger
		err error
	)
	if isProd {
		log, err = zap.NewProduction()
	} else {
		log, err = zap.NewDevelopment()
	}
	if err != nil {
		return nil, fmt.Errorf("init zap logger: %w", err)
	}
	return log, nil
}
