// Package validator adapts go-playground/validator/v10 for Echo so request DTOs
// use declarative struct tags instead of hand-written validation boilerplate.
package validator

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	pgvalidator "github.com/go-playground/validator/v10"
)

// Validator satisfies echo.Validator using go-playground/validator/v10.
type Validator struct {
	validate *pgvalidator.Validate
}

// New constructs a Validator that reports JSON tag names in error messages.
func New() *Validator {
	v := pgvalidator.New(pgvalidator.WithRequiredStructEnabled())
	v.RegisterTagNameFunc(func(fld reflect.StructField) string {
		name := strings.SplitN(fld.Tag.Get("json"), ",", 2)[0]
		if name == "" || name == "-" {
			return fld.Name
		}
		return name
	})
	return &Validator{validate: v}
}

// Validate checks struct tags on i.
func (v *Validator) Validate(i any) error {
	return v.validate.Struct(i)
}

// FormatErrors converts validator.ValidationErrors into a client-safe field map.
// Returns (nil, false) if err is not a ValidationErrors value.
func FormatErrors(err error) (map[string]string, bool) {
	var validationErrs pgvalidator.ValidationErrors
	if !errors.As(err, &validationErrs) {
		return nil, false
	}

	fields := make(map[string]string, len(validationErrs))
	for _, fe := range validationErrs {
		fields[fe.Field()] = describeRule(fe)
	}
	return fields, true
}

func describeRule(fe pgvalidator.FieldError) string {
	switch fe.Tag() {
	case "required":
		return "is required"
	case "min":
		return fmt.Sprintf("must be at least %s characters", fe.Param())
	case "max":
		return fmt.Sprintf("must be at most %s characters", fe.Param())
	case "uuid":
		return "must be a valid UUID"
	default:
		if fe.Param() != "" {
			return fmt.Sprintf("failed %s=%s validation", fe.Tag(), fe.Param())
		}
		return fmt.Sprintf("failed %s validation", fe.Tag())
	}
}
