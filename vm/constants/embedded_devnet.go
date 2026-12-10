//go:build devnet

package constants

// The devnet build shortens the administrator and soft delays so a
// two-step Settlement admin call completes in minutes. It also shortens
// the minimum withdrawal delay, so a domain registered at the minimum
// delay finalizes its batches about 5 minutes after acceptance. A
// Settlement fee epoch lasts 60 momenta and embedded contract updates
// run at most every 30 momenta, so a fee epoch settles about 15 minutes
// after it starts. The fallback opens after 6 to 15 momenta and a new
// domain's grace lasts 60 momenta. A domain registered at the minimum
// delays completes a runtimeConfig change 60 momenta, about 10
// minutes, after the call that starts it. A pause lasts at most seven
// fee epochs and its cooldown is one, so the devnet flows can pause
// twice within an hour. Never run a devnet build on any other network.
func init() {
	MinAdministratorDelay = 12
	MinSoftDelay = 6
	WithdrawalDelayMin = 30
	FeeEpochMomentums = 60
	UpdateMinNumMomentums = 30
	FallbackDelayMin = 6
	FallbackDelayMax = 15
	DomainActivationGrace = 60
	MinRuntimeUpgradeDelay = 60
	MaxPauseDuration = 420
	PauseCooldown = 60
}
