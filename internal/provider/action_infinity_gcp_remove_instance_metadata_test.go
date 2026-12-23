/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/googleapis/gax-go/v2/apierror"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/pexip/terraform-provider-infinity/internal/test"
)

// fakeGCPMetadataClient is an in-memory gcpInstanceMetadataClient.
type fakeGCPMetadataClient struct {
	mu sync.Mutex

	metadata *computepb.Metadata
	// setErrors are returned by successive SetMetadata calls before it succeeds.
	setErrors []error
	getErr    error

	getCalls int
	setCalls []*computepb.Metadata
	closed   bool
	target   [3]string
}

func (f *fakeGCPMetadataClient) GetMetadata(ctx context.Context, project, zone, instance string) (*computepb.Metadata, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getCalls++
	f.target = [3]string{project, zone, instance}
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.metadata, nil
}

func (f *fakeGCPMetadataClient) SetMetadata(ctx context.Context, project, zone, instance string, metadata *computepb.Metadata) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setCalls = append(f.setCalls, metadata)
	if len(f.setErrors) > 0 {
		err := f.setErrors[0]
		f.setErrors = f.setErrors[1:]
		return err
	}
	f.metadata = &computepb.Metadata{Fingerprint: strPtr("fp-new"), Items: metadata.Items}
	return nil
}

func (f *fakeGCPMetadataClient) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func strPtr(s string) *string { return &s }

func metadataItem(key, value string) *computepb.Items {
	return &computepb.Items{Key: strPtr(key), Value: strPtr(value)}
}

func metadataKeys(md *computepb.Metadata) []string {
	keys := make([]string, 0, len(md.GetItems()))
	for _, item := range md.GetItems() {
		keys = append(keys, item.GetKey())
	}
	return keys
}

func newManagerMetadata() *computepb.Metadata {
	return &computepb.Metadata{
		Fingerprint: strPtr("fp-1"),
		Items: []*computepb.Items{
			metadataItem("management_node_config", "secret"),
			metadataItem("serial-port-enable", "true"),
		},
	}
}

func newConfNodeMetadata() *computepb.Metadata {
	return &computepb.Metadata{
		Fingerprint: strPtr("fp-1"),
		Items: []*computepb.Items{
			metadataItem("serial-port-enable", "true"),
			metadataItem("conferencing_node_config", "secret"),
		},
	}
}

func preconditionFailedErr(t *testing.T) error {
	t.Helper()
	apiErr, ok := apierror.FromError(&googleapi.Error{Code: http.StatusPreconditionFailed, Message: "fingerprint mismatch"})
	require.True(t, ok)
	return apiErr
}

// runGCPRemoveInstanceMetadataAction applies a test config whose
// terraform_data resource triggers the action, and returns the fake client.
func runGCPRemoveInstanceMetadataAction(t *testing.T, folder string, metadata *computepb.Metadata) *fakeGCPMetadataClient {
	t.Helper()

	fake := &fakeGCPMetadataClient{metadata: metadata}
	p := newTestProvider(nil).(*PexipProvider)
	p.gcpMetadataClientFactory = func(ctx context.Context, credentials string) (gcpInstanceMetadataClient, error) {
		return fake, nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){
			"infinity": providerserver.NewProtocol6WithError(p),
		},
		Steps: []resource.TestStep{
			{
				// Creating the terraform_data resource triggers the action.
				Config: test.LoadTestFolder(t, folder),
			},
		},
	})

	fake.mu.Lock()
	defer fake.mu.Unlock()
	require.True(t, fake.closed)
	return fake
}

func TestInfinityGCPRemoveInstanceMetadataAction(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	t.Run("explicit keys", func(t *testing.T) {
		t.Parallel()
		fake := runGCPRemoveInstanceMetadataAction(t, "action_infinity_gcp_remove_instance_metadata_full", newManagerMetadata())

		require.Equal(t, [3]string{"tf-test-project", "europe-west1-b", "tf-test-manager"}, fake.target)
		require.Len(t, fake.setCalls, 1)
		require.Equal(t, "fp-1", fake.setCalls[0].GetFingerprint())
		require.Equal(t, []string{"serial-port-enable"}, metadataKeys(fake.metadata))
	})

	t.Run("detects the conferencing node key when keys is not set", func(t *testing.T) {
		t.Parallel()
		fake := runGCPRemoveInstanceMetadataAction(t, "action_infinity_gcp_remove_instance_metadata_min", newConfNodeMetadata())

		require.Equal(t, [3]string{"tf-test-project", "europe-west1-b", "tf-test-conf-node"}, fake.target)
		require.Len(t, fake.setCalls, 1)
		require.Equal(t, []string{"serial-port-enable"}, metadataKeys(fake.metadata))
	})

	t.Run("detects the management node key when keys is not set", func(t *testing.T) {
		t.Parallel()
		fake := runGCPRemoveInstanceMetadataAction(t, "action_infinity_gcp_remove_instance_metadata_min", newManagerMetadata())

		require.Len(t, fake.setCalls, 1)
		require.Equal(t, []string{"serial-port-enable"}, metadataKeys(fake.metadata))
	})
}

func TestRemoveGCPInstanceMetadataKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("removes only the requested keys", func(t *testing.T) {
		t.Parallel()
		fake := &fakeGCPMetadataClient{metadata: newManagerMetadata()}

		removed, err := removeGCPInstanceMetadataKeys(ctx, fake, "p", "z", "i", []string{"management_node_config", "missing"})

		require.NoError(t, err)
		require.Equal(t, []string{"management_node_config"}, removed)
		require.Len(t, fake.setCalls, 1)
		require.Equal(t, "fp-1", fake.setCalls[0].GetFingerprint())
		require.Equal(t, []string{"serial-port-enable"}, metadataKeys(fake.metadata))
	})

	t.Run("does nothing when no keys are present", func(t *testing.T) {
		t.Parallel()
		fake := &fakeGCPMetadataClient{metadata: &computepb.Metadata{
			Fingerprint: strPtr("fp-1"),
			Items:       []*computepb.Items{metadataItem("serial-port-enable", "true")},
		}}

		removed, err := removeGCPInstanceMetadataKeys(ctx, fake, "p", "z", "i", []string{"management_node_config"})

		require.NoError(t, err)
		require.Empty(t, removed)
		require.Empty(t, fake.setCalls)
	})

	t.Run("handles instances with no metadata", func(t *testing.T) {
		t.Parallel()
		fake := &fakeGCPMetadataClient{metadata: nil}

		removed, err := removeGCPInstanceMetadataKeys(ctx, fake, "p", "z", "i", []string{"management_node_config"})

		require.NoError(t, err)
		require.Empty(t, removed)
		require.Empty(t, fake.setCalls)
	})

	t.Run("retries when the fingerprint is stale", func(t *testing.T) {
		t.Parallel()
		fake := &fakeGCPMetadataClient{
			metadata:  newManagerMetadata(),
			setErrors: []error{preconditionFailedErr(t)},
		}

		removed, err := removeGCPInstanceMetadataKeys(ctx, fake, "p", "z", "i", []string{"management_node_config"})

		require.NoError(t, err)
		require.Equal(t, []string{"management_node_config"}, removed)
		require.Equal(t, 2, fake.getCalls)
		require.Len(t, fake.setCalls, 2)
	})

	t.Run("gives up after repeated fingerprint conflicts", func(t *testing.T) {
		t.Parallel()
		errs := make([]error, gcpMetadataUpdateAttempts)
		for i := range errs {
			errs[i] = preconditionFailedErr(t)
		}
		fake := &fakeGCPMetadataClient{metadata: newManagerMetadata(), setErrors: errs}

		_, err := removeGCPInstanceMetadataKeys(ctx, fake, "p", "z", "i", []string{"management_node_config"})

		require.ErrorContains(t, err, "kept changing")
		require.Len(t, fake.setCalls, gcpMetadataUpdateAttempts)
	})

	t.Run("does not retry other errors", func(t *testing.T) {
		t.Parallel()
		fake := &fakeGCPMetadataClient{
			metadata:  newManagerMetadata(),
			setErrors: []error{errors.New("permission denied")},
		}

		_, err := removeGCPInstanceMetadataKeys(ctx, fake, "p", "z", "i", []string{"management_node_config"})

		require.ErrorContains(t, err, "permission denied")
		require.Len(t, fake.setCalls, 1)
	})

	t.Run("returns read errors", func(t *testing.T) {
		t.Parallel()
		fake := &fakeGCPMetadataClient{getErr: errors.New("instance not found")}

		_, err := removeGCPInstanceMetadataKeys(ctx, fake, "p", "z", "i", []string{"management_node_config"})

		require.ErrorContains(t, err, "instance not found")
		require.Empty(t, fake.setCalls)
	})
}

func TestGCPCredentials(t *testing.T) {
	t.Parallel()

	t.Run("accepts inline JSON", func(t *testing.T) {
		t.Parallel()
		b, err := loadGCPCredentialsJSON(`  {"type": "service_account"}  `)
		require.NoError(t, err)
		require.JSONEq(t, `{"type": "service_account"}`, string(b))
	})

	t.Run("reads a file path", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "key.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"type": "authorized_user"}`), 0o600))

		b, err := loadGCPCredentialsJSON(path)
		require.NoError(t, err)
		require.JSONEq(t, `{"type": "authorized_user"}`, string(b))
	})

	t.Run("errors on a missing file", func(t *testing.T) {
		t.Parallel()
		_, err := loadGCPCredentialsJSON(filepath.Join(t.TempDir(), "missing.json"))
		require.ErrorContains(t, err, "could not be read as a file")
	})

	for _, credType := range []option.CredentialsType{option.ServiceAccount, option.AuthorizedUser, option.ImpersonatedServiceAccount, option.ExternalAccount} {
		t.Run("allows "+string(credType), func(t *testing.T) {
			t.Parallel()
			got, err := gcpCredentialsType([]byte(`{"type": "` + string(credType) + `"}`))
			require.NoError(t, err)
			require.Equal(t, credType, got)
		})
	}

	t.Run("rejects other types", func(t *testing.T) {
		t.Parallel()
		_, err := gcpCredentialsType([]byte(`{"type": "external_account_authorized_user_x"}`))
		require.ErrorContains(t, err, "unsupported credentials type")
	})

	t.Run("rejects invalid JSON", func(t *testing.T) {
		t.Parallel()
		_, err := gcpCredentialsType([]byte(`not json`))
		require.ErrorContains(t, err, "not valid JSON")
	})
}
