package rkit

var (
	BuildJoinClause       = buildJoinClause
	NamedPlaceHolder      = namedPlaceHolder
	SetWithPlaceHolder    = setWithPlaceHolder
	JoinFields            = joinFields
	InvalidateCacheRecord = invalidateCacheRecord
)

func (opt *QueryOption) AllJoins() []Join {
	return opt.allJoins()
}

