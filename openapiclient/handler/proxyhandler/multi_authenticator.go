// Copyright 2026 RelyChan Pte. Ltd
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

package proxyhandler

import (
	"errors"
	"net/http"

	"github.com/relychan/gohttpc/authc/authscheme"
)

// multiAuthenticator applies the credentials of all schemes in a security requirement.
type multiAuthenticator []authscheme.HTTPClientAuthenticator

var (
	_ authscheme.HTTPClientAuthenticator = multiAuthenticator(nil)
	_ authscheme.CredentialInvalidator   = multiAuthenticator(nil)
)

// Authenticate injects every credential into the request.
func (ma multiAuthenticator) Authenticate(
	req *http.Request,
	options ...authscheme.AuthenticateOption,
) error {
	for _, authenticator := range ma {
		err := authenticator.Authenticate(req, options...)
		if err != nil {
			return err
		}
	}

	return nil
}

// InvalidateCredential drops cached credentials that the server rejected.
func (ma multiAuthenticator) InvalidateCredential(req *http.Request) {
	for _, authenticator := range ma {
		invalidator, ok := authenticator.(authscheme.CredentialInvalidator)
		if ok {
			invalidator.InvalidateCredential(req)
		}
	}
}

// Close terminates internal processes of all authenticators.
func (ma multiAuthenticator) Close() error {
	errs := make([]error, 0, len(ma))

	for _, authenticator := range ma {
		errs = append(errs, authenticator.Close())
	}

	return errors.Join(errs...)
}

// unwrap returns nil if there is no authenticator, or the inner one if it is the only item.
func (ma multiAuthenticator) unwrap() authscheme.HTTPClientAuthenticator {
	switch len(ma) {
	case 0:
		return nil
	case 1:
		return ma[0]
	default:
		return ma
	}
}
