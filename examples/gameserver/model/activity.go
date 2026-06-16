package model

//go:generate go run github.com/yourorg/pdata/cmd/pdatagen .

// ActivityData 活动数据:整个打包成 msgpack,存在 field "activitydata"
type ActivityData struct {
	Progress   int            `orm:"progress" msgpack:"progress"`
	ClaimedIDs []string       `orm:"claimed_ids" msgpack:"claimed_ids"`
	Extra      map[string]int `orm:"extra" msgpack:"extra"`
	TestID     uint32         `orm:"test_id" msgpack:"test_id"`
}
