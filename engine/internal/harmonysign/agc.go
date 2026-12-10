package harmonysign

// Reverse-engineered endpoint facts of the DevEco automatic-signing chain.
// Keeping every wire constant in one file is what lets a single audit answer
// "which Huawei surface does Vilox talk to" instead of hunting through call
// sites. These are operator-account self-service operations, identical in
// shape to what DevEco itself performs.

const (
	// authBaseURL serves the OAuth login page and the token exchange APIs.
	authBaseURL = "https://devecostudio.huawei.com"
	// cloudBaseURL serves the signing APIs (certificate, device, profile).
	cloudBaseURL = "https://connect-api.cloud.huawei.com"

	loginAuthPath      = "console/DevEcoIDE/apply"
	loginSuccessPath   = "console/DevEcoIDE/loginSuccess"
	tempTokenCheckPath = "authrouter/auth/api/temptoken/check"
	jwtTokenCheckPath  = "authrouter/auth/api/jwToken/check"

	apiUserTeam         = "/api/ups/user-permission-service/v1/user-team-list"
	apiCertList         = "/api/cps/harmony-cert-manage/v1/cert/list"
	apiCertAdd          = "/api/cps/harmony-cert-manage/v1/cert/add"
	apiDeviceList       = "/api/cps/device-manage/v1/device/list"
	apiDeviceAdd        = "/api/cps/device-manage/v1/device/add"
	apiTestProvisionAdd = "/api/cps/provision-manage/v1/ide/test/provision/add"
	apiProvisionDelete  = "/api/cps/provision-manage/v1/provision/delete"
	apiReapplyURL       = "/api/amis/app-manage/v1/objects/url/reapply"

	loginAppID = "1007"
	// loginProtocolVersion is the DevEco login-chain build whose wire shape is
	// reproduced here. It is an external integration fact, not Vilox's product
	// version; change it only when the Huawei login chain is re-verified.
	loginProtocolVersion = "26.0.0.821"

	// deviceTypePhone is AGC's numeric device-type code for phones. Tablets
	// share the phone debug-profile form in the DevEco flow.
	deviceTypePhone = 4

	keyAlias     = "debugKey"
	keyAlgorithm = "SHA256withECDSA"

	// errTokenInvalidCode is returned inside otherwise-successful responses
	// when the access token has been invalidated server-side.
	errTokenInvalidCode = 4000
	// errDeviceDuplicate covers "device name already exists" and "udid
	// already registered"; both mean the desired end state already holds.
	errDeviceDuplicate     = 205389857
	errDeviceUDIDDuplicate = 205389858

	userAgent      = "Chrome/49.0.2623.75"
	acceptLanguage = "zh-CN"
)
