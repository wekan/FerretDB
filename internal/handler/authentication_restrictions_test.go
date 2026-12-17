// Copyright 2021 FerretDB Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package handler

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestAuthenticationRestrictions(t *testing.T) {
	peer := netip.MustParseAddr("2001:db8:1::a")
	local := netip.MustParseAddr("::ffff:192.0.2.1")
	rule := must.NotFail(types.NewDocument("clientSource", must.NotFail(types.NewArray("2001:db8:1::/64")), "serverAddress", must.NotFail(types.NewArray("192.0.2.1"))))
	rules := must.NotFail(types.NewArray(rule))
	doc := must.NotFail(types.NewDocument("authenticationRestrictions", rules))
	for _, tc := range []struct {
		peer, local netip.Addr
		allow       bool
	}{
		{peer, local, true},
		{local, peer, false},
		{netip.MustParseAddr("2001:db8:2::a"), local, false},
		{peer, netip.MustParseAddr("192.0.2.2"), false},
		{netip.Addr{}, netip.Addr{}, false},
	} {
		_, allowed, err := authenticationRestrictions(doc, tc.peer, tc.local)
		require.NoError(t, err)
		require.Equal(t, tc.allow, allowed)
	}
	rules.Append(must.NotFail(types.NewDocument("clientSource", must.NotFail(types.NewArray("192.0.2.0/33")))))
	_, allowed, err := authenticationRestrictions(doc, peer, local)
	require.Error(t, err)
	require.False(t, allowed)
}
