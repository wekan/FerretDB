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
	"context"
	"net/netip"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// authenticationRestrictions validates every rule, including alternatives after
// a match. Callers saving a user only need the validated array.
func authenticationRestrictions(doc *types.Document, peer, local netip.Addr) (*types.Array, bool, error) {
	if !doc.Has("authenticationRestrictions") {
		return nil, true, nil
	}
	rules, err := common.GetRequiredParam[*types.Array](doc, "authenticationRestrictions")
	if err != nil {
		return nil, false, err
	}
	allowed := rules.Len() == 0
	for i := range rules.Len() {
		raw, _ := rules.Get(i)
		rule, ok := raw.(*types.Document)
		if !ok || rule.Len() == 0 {
			return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Expected a non-empty authentication restriction document")
		}
		if _, dup := rule.DuplicateKey(); dup {
			return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Duplicate authentication restriction")
		}
		matches := true
		for _, field := range rule.Keys() {
			var addr netip.Addr
			switch field {
			case "clientSource":
				addr = peer
			case "serverAddress":
				addr = local
			default:
				return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParseInput, "Unknown authentication restriction "+field)
			}
			values, err := common.GetRequiredParam[*types.Array](rule, field)
			if err != nil {
				return nil, false, err
			}
			found := false
			for j := range values.Len() {
				v, _ := values.Get(j)
				s, ok := v.(string)
				if !ok {
					return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "Expected an IP address or CIDR string")
				}
				prefix, err := netip.ParsePrefix(s)
				if err != nil {
					ip, err := netip.ParseAddr(s)
					if err != nil || ip.Zone() != "" {
						return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Invalid IP address or CIDR in "+field)
					}
					prefix = netip.PrefixFrom(ip, ip.BitLen())
				}
				if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
					prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
				}
				if addr.IsValid() && prefix.Contains(addr.WithZone("").Unmap()) {
					found = true
				}
			}
			matches = matches && found
		}
		allowed = allowed || matches
	}
	return rules, allowed, nil
}

// A login must match at least one alternative in every restricted role.
func (h *Handler) roleLoginAllowed(ctx context.Context, user *types.Document, db string, peer, local netip.Addr) bool {
	raw, _ := user.Get("roles")
	if raw == nil {
		return true
	}
	ctx, roles, err := h.resolveUserRoles(ctx, db, raw)
	if err != nil {
		return false
	}
	roles = common.ExpandCustomRoles(ctx, roles)
	for i := range roles.Len() {
		ref := must.NotFail(roles.Get(i)).(*types.Document)
		key := common.RoleReference{DB: must.NotFail(ref.Get("db")).(string), Name: must.NotFail(ref.Get("role")).(string)}
		rules := common.CustomRoles(ctx)[key].Restrictions
		if rules.Len() == 0 {
			continue
		}
		doc := must.NotFail(types.NewDocument("authenticationRestrictions", rules))
		if _, allowed, err := authenticationRestrictions(doc, peer, local); err != nil || !allowed {
			return false
		}
	}
	return true
}

// MongoDB preserves direct role rules and renders inherited hosts as CIDRs.
func roleRestrictionGroups(ctx context.Context, roles *types.Array, direct common.RoleReference) *types.Array {
	result := types.MakeArray(roles.Len())
	for i := range roles.Len() {
		ref := must.NotFail(roles.Get(i)).(*types.Document)
		key := common.RoleReference{DB: must.NotFail(ref.Get("db")).(string), Name: must.NotFail(ref.Get("role")).(string)}
		rules := common.CustomRoles(ctx)[key].Restrictions
		if rules.Len() == 0 {
			continue
		}
		group := rules.DeepCopy()
		if key != direct {
			normalizeRoleHosts(group)
		}
		result.Append(group)
	}
	return result
}

func normalizeRoleHosts(group *types.Array) {
	for j := range group.Len() {
		rule := must.NotFail(group.Get(j)).(*types.Document)
		for _, field := range rule.Keys() {
			values := must.NotFail(rule.Get(field)).(*types.Array)
			for k := range values.Len() {
				value := must.NotFail(values.Get(k)).(string)
				if addr, err := netip.ParseAddr(value); err == nil {
					must.NoError(values.Set(k, netip.PrefixFrom(addr, addr.BitLen()).String()))
				}
			}
		}
	}
}
