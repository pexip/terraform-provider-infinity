/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package validators

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// PositiveDurationValidator checks if a string is a Go duration greater than zero.
type PositiveDurationValidator struct{}

func (v PositiveDurationValidator) Description(_ context.Context) string {
	return "Value must be a positive duration such as 30s or 15m"
}

func (v PositiveDurationValidator) MarkdownDescription(_ context.Context) string {
	return "Value must be a **positive duration** such as `30s` or `15m`"
}

func (v PositiveDurationValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	raw := req.ConfigValue.ValueString()
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid Duration",
			fmt.Sprintf("The value %q is not a positive duration. Use a number with a unit, such as 30s, 10m or 1h.", raw),
		)
	}
}

// PositiveDuration returns an instance of the positive duration validator.
func PositiveDuration() validator.String {
	return PositiveDurationValidator{}
}
