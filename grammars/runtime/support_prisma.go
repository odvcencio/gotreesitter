//go:build !grammar_subset || grammar_subset_prisma

package grammarruntime

import "sync"

var prismaRuntimeOnce sync.Once

// RegisterPrismaSupport registers the runtime support for prisma.
func RegisterPrismaSupport() {
	prismaRuntimeOnce.Do(func() {
		registerPrismaLexExact()
	})
}
