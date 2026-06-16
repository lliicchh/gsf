package model

// Wallet 钱包:coins/diamonds 平铺以支持 HINCRBY
type Wallet struct {
	Coins    int64 `orm:"coins,atomic"`
	Diamonds int64 `orm:"diamonds,atomic"`
}
