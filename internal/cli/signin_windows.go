package cli

import "github.com/cookwithcravv/cravv-connect/internal/install"

var _ signInService = (*install.RunKey)(nil)
