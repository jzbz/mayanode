# ShieldedMemoConfig

## Properties

Name | Type | Description | Notes
------------ | ------------- | ------------- | -------------
**UnifiedAddress** | Pointer to **string** | Zcash Unified Address for receiving shielded memos | [optional] 
**Uivk** | Pointer to **string** | Unified Incoming Viewing Key (UIVK) containing both Sapling and Orchard components | [optional] 
**Enabled** | **bool** | Whether shielded memo support is enabled | 
**TrialDecryptionEnabled** | **bool** | Whether bifrost should trial-decrypt shielded outputs to recover memos. Resolved from the ZECShieldedMemoTrialDecryption mimir with constant fallback, so bifrost never interprets a raw mimir value. | 

## Methods

### NewShieldedMemoConfig

`func NewShieldedMemoConfig(enabled bool, trialDecryptionEnabled bool, ) *ShieldedMemoConfig`

NewShieldedMemoConfig instantiates a new ShieldedMemoConfig object
This constructor will assign default values to properties that have it defined,
and makes sure properties required by API are set, but the set of arguments
will change when the set of required properties is changed

### NewShieldedMemoConfigWithDefaults

`func NewShieldedMemoConfigWithDefaults() *ShieldedMemoConfig`

NewShieldedMemoConfigWithDefaults instantiates a new ShieldedMemoConfig object
This constructor will only assign default values to properties that have it defined,
but it doesn't guarantee that properties required by API are set

### GetUnifiedAddress

`func (o *ShieldedMemoConfig) GetUnifiedAddress() string`

GetUnifiedAddress returns the UnifiedAddress field if non-nil, zero value otherwise.

### GetUnifiedAddressOk

`func (o *ShieldedMemoConfig) GetUnifiedAddressOk() (*string, bool)`

GetUnifiedAddressOk returns a tuple with the UnifiedAddress field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetUnifiedAddress

`func (o *ShieldedMemoConfig) SetUnifiedAddress(v string)`

SetUnifiedAddress sets UnifiedAddress field to given value.

### HasUnifiedAddress

`func (o *ShieldedMemoConfig) HasUnifiedAddress() bool`

HasUnifiedAddress returns a boolean if a field has been set.

### GetUivk

`func (o *ShieldedMemoConfig) GetUivk() string`

GetUivk returns the Uivk field if non-nil, zero value otherwise.

### GetUivkOk

`func (o *ShieldedMemoConfig) GetUivkOk() (*string, bool)`

GetUivkOk returns a tuple with the Uivk field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetUivk

`func (o *ShieldedMemoConfig) SetUivk(v string)`

SetUivk sets Uivk field to given value.

### HasUivk

`func (o *ShieldedMemoConfig) HasUivk() bool`

HasUivk returns a boolean if a field has been set.

### GetEnabled

`func (o *ShieldedMemoConfig) GetEnabled() bool`

GetEnabled returns the Enabled field if non-nil, zero value otherwise.

### GetEnabledOk

`func (o *ShieldedMemoConfig) GetEnabledOk() (*bool, bool)`

GetEnabledOk returns a tuple with the Enabled field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetEnabled

`func (o *ShieldedMemoConfig) SetEnabled(v bool)`

SetEnabled sets Enabled field to given value.


### GetTrialDecryptionEnabled

`func (o *ShieldedMemoConfig) GetTrialDecryptionEnabled() bool`

GetTrialDecryptionEnabled returns the TrialDecryptionEnabled field if non-nil, zero value otherwise.

### GetTrialDecryptionEnabledOk

`func (o *ShieldedMemoConfig) GetTrialDecryptionEnabledOk() (*bool, bool)`

GetTrialDecryptionEnabledOk returns a tuple with the TrialDecryptionEnabled field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetTrialDecryptionEnabled

`func (o *ShieldedMemoConfig) SetTrialDecryptionEnabled(v bool)`

SetTrialDecryptionEnabled sets TrialDecryptionEnabled field to given value.



[[Back to Model list]](../README.md#documentation-for-models) [[Back to API list]](../README.md#documentation-for-api-endpoints) [[Back to README]](../README.md)


