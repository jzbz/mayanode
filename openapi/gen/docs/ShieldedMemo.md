# ShieldedMemo

## Properties

Name | Type | Description | Notes
------------ | ------------- | ------------- | -------------
**UnifiedAddress** | Pointer to **string** | Unified Address that accepts shielded memo outputs. | [optional] 
**IvkSapling** | Pointer to **string** | Sapling Incoming Viewing Key for memo decryption. | [optional] 
**IvkOrchard** | Pointer to **string** | Orchard Incoming Viewing Key for memo decryption. | [optional] 
**Enabled** | Pointer to **bool** | Indicates whether shielded memo processing is enabled. | [optional] 

## Methods

### NewShieldedMemo

`func NewShieldedMemo() *ShieldedMemo`

NewShieldedMemo instantiates a new ShieldedMemo object
This constructor will assign default values to properties that have it defined,
and makes sure properties required by API are set, but the set of arguments
will change when the set of required properties is changed

### NewShieldedMemoWithDefaults

`func NewShieldedMemoWithDefaults() *ShieldedMemo`

NewShieldedMemoWithDefaults instantiates a new ShieldedMemo object
This constructor will only assign default values to properties that have it defined,
but it doesn't guarantee that properties required by API are set

### GetUnifiedAddress

`func (o *ShieldedMemo) GetUnifiedAddress() string`

GetUnifiedAddress returns the UnifiedAddress field if non-nil, zero value otherwise.

### GetUnifiedAddressOk

`func (o *ShieldedMemo) GetUnifiedAddressOk() (*string, bool)`

GetUnifiedAddressOk returns a tuple with the UnifiedAddress field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetUnifiedAddress

`func (o *ShieldedMemo) SetUnifiedAddress(v string)`

SetUnifiedAddress sets UnifiedAddress field to given value.

### HasUnifiedAddress

`func (o *ShieldedMemo) HasUnifiedAddress() bool`

HasUnifiedAddress returns a boolean if a field has been set.

### GetIvkSapling

`func (o *ShieldedMemo) GetIvkSapling() string`

GetIvkSapling returns the IvkSapling field if non-nil, zero value otherwise.

### GetIvkSaplingOk

`func (o *ShieldedMemo) GetIvkSaplingOk() (*string, bool)`

GetIvkSaplingOk returns a tuple with the IvkSapling field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetIvkSapling

`func (o *ShieldedMemo) SetIvkSapling(v string)`

SetIvkSapling sets IvkSapling field to given value.

### HasIvkSapling

`func (o *ShieldedMemo) HasIvkSapling() bool`

HasIvkSapling returns a boolean if a field has been set.

### GetIvkOrchard

`func (o *ShieldedMemo) GetIvkOrchard() string`

GetIvkOrchard returns the IvkOrchard field if non-nil, zero value otherwise.

### GetIvkOrchardOk

`func (o *ShieldedMemo) GetIvkOrchardOk() (*string, bool)`

GetIvkOrchardOk returns a tuple with the IvkOrchard field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetIvkOrchard

`func (o *ShieldedMemo) SetIvkOrchard(v string)`

SetIvkOrchard sets IvkOrchard field to given value.

### HasIvkOrchard

`func (o *ShieldedMemo) HasIvkOrchard() bool`

HasIvkOrchard returns a boolean if a field has been set.

### GetEnabled

`func (o *ShieldedMemo) GetEnabled() bool`

GetEnabled returns the Enabled field if non-nil, zero value otherwise.

### GetEnabledOk

`func (o *ShieldedMemo) GetEnabledOk() (*bool, bool)`

GetEnabledOk returns a tuple with the Enabled field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetEnabled

`func (o *ShieldedMemo) SetEnabled(v bool)`

SetEnabled sets Enabled field to given value.

### HasEnabled

`func (o *ShieldedMemo) HasEnabled() bool`

HasEnabled returns a boolean if a field has been set.


[[Back to Model list]](../README.md#documentation-for-models) [[Back to API list]](../README.md#documentation-for-api-endpoints) [[Back to README]](../README.md)


