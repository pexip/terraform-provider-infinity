/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// pollUntilReady calls check every pollInterval until it succeeds `required`
// times in a row or the timeout expires. A failed check resets the count.
// It returns the value from the last successful check. subject is used in log
// messages, for example "Infinity Manager".
func pollUntilReady[T any](ctx context.Context, subject string, timeout, pollInterval time.Duration, required int, check func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var (
		zero      T
		result    T
		lastErr   error
		successes int
		attempt   int
	)

	for {
		attempt++
		v, err := check(ctx)
		switch {
		case err == nil:
			successes++
			result = v
			tflog.Debug(ctx, subject+" readiness check succeeded", map[string]interface{}{
				"attempt": attempt, "successes": successes, "required": required,
			})
			if successes >= required {
				return result, nil
			}
		case ctx.Err() != nil:
			// The deadline expired during the request; report the last real error.
		default:
			successes = 0
			lastErr = err
			tflog.Debug(ctx, subject+" not ready yet", map[string]interface{}{
				"attempt": attempt, "error": err.Error(),
			})
		}

		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if lastErr == nil {
				lastErr = errors.New("no successful response received")
			}
			return zero, fmt.Errorf("gave up after %d attempts; last error: %w", attempt, lastErr)
		case <-timer.C:
		}
	}
}

func parseDurationAttr(v types.String, p path.Path) (time.Duration, diag.Diagnostics) {
	var diags diag.Diagnostics
	d, err := time.ParseDuration(v.ValueString())
	if err != nil {
		diags.AddAttributeError(p, "Invalid Duration", fmt.Sprintf("Cannot parse %q as a duration: %s", v.ValueString(), err))
	}
	return d, diags
}
