# OutboundFee

## Properties

Name | Type | Description | Notes
------------ | ------------- | ------------- | -------------
**Asset** | **string** | the asset to display the outbound fee for | 
**OutboundFee** | **string** | the asset&#39;s outbound fee, in (1e8-format) units of the asset | 
**FeeWithheldCacao** | Pointer to **string** | Total CACAO the network has withheld as fees to later cover gas costs for this asset&#39;s outbounds | [optional] 
**FeeSpentCacao** | Pointer to **string** | Total CACAO the network has spent to reimburse gas costs for this asset&#39;s outbounds | [optional] 
**SurplusCacao** | Pointer to **string** | amount of CACAO by which the fee_withheld_cacao exceeds the fee_spent_cacao | [optional] 
**DynamicMultiplierBasisPoints** | Pointer to **string** | dynamic multiplier basis points, based on the surplus_cacao, affecting the size of the outbound_fee | [optional] 

## Methods

### NewOutboundFee

`func NewOutboundFee(asset string, outboundFee string, ) *OutboundFee`

NewOutboundFee instantiates a new OutboundFee object
This constructor will assign default values to properties that have it defined,
and makes sure properties required by API are set, but the set of arguments
will change when the set of required properties is changed

### NewOutboundFeeWithDefaults

`func NewOutboundFeeWithDefaults() *OutboundFee`

NewOutboundFeeWithDefaults instantiates a new OutboundFee object
This constructor will only assign default values to properties that have it defined,
but it doesn't guarantee that properties required by API are set

### GetAsset

`func (o *OutboundFee) GetAsset() string`

GetAsset returns the Asset field if non-nil, zero value otherwise.

### GetAssetOk

`func (o *OutboundFee) GetAssetOk() (*string, bool)`

GetAssetOk returns a tuple with the Asset field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetAsset

`func (o *OutboundFee) SetAsset(v string)`

SetAsset sets Asset field to given value.


### GetOutboundFee

`func (o *OutboundFee) GetOutboundFee() string`

GetOutboundFee returns the OutboundFee field if non-nil, zero value otherwise.

### GetOutboundFeeOk

`func (o *OutboundFee) GetOutboundFeeOk() (*string, bool)`

GetOutboundFeeOk returns a tuple with the OutboundFee field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetOutboundFee

`func (o *OutboundFee) SetOutboundFee(v string)`

SetOutboundFee sets OutboundFee field to given value.


### GetFeeWithheldCacao

`func (o *OutboundFee) GetFeeWithheldCacao() string`

GetFeeWithheldCacao returns the FeeWithheldCacao field if non-nil, zero value otherwise.

### GetFeeWithheldCacaoOk

`func (o *OutboundFee) GetFeeWithheldCacaoOk() (*string, bool)`

GetFeeWithheldCacaoOk returns a tuple with the FeeWithheldCacao field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetFeeWithheldCacao

`func (o *OutboundFee) SetFeeWithheldCacao(v string)`

SetFeeWithheldCacao sets FeeWithheldCacao field to given value.

### HasFeeWithheldCacao

`func (o *OutboundFee) HasFeeWithheldCacao() bool`

HasFeeWithheldCacao returns a boolean if a field has been set.

### GetFeeSpentCacao

`func (o *OutboundFee) GetFeeSpentCacao() string`

GetFeeSpentCacao returns the FeeSpentCacao field if non-nil, zero value otherwise.

### GetFeeSpentCacaoOk

`func (o *OutboundFee) GetFeeSpentCacaoOk() (*string, bool)`

GetFeeSpentCacaoOk returns a tuple with the FeeSpentCacao field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetFeeSpentCacao

`func (o *OutboundFee) SetFeeSpentCacao(v string)`

SetFeeSpentCacao sets FeeSpentCacao field to given value.

### HasFeeSpentCacao

`func (o *OutboundFee) HasFeeSpentCacao() bool`

HasFeeSpentCacao returns a boolean if a field has been set.

### GetSurplusCacao

`func (o *OutboundFee) GetSurplusCacao() string`

GetSurplusCacao returns the SurplusCacao field if non-nil, zero value otherwise.

### GetSurplusCacaoOk

`func (o *OutboundFee) GetSurplusCacaoOk() (*string, bool)`

GetSurplusCacaoOk returns a tuple with the SurplusCacao field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetSurplusCacao

`func (o *OutboundFee) SetSurplusCacao(v string)`

SetSurplusCacao sets SurplusCacao field to given value.

### HasSurplusCacao

`func (o *OutboundFee) HasSurplusCacao() bool`

HasSurplusCacao returns a boolean if a field has been set.

### GetDynamicMultiplierBasisPoints

`func (o *OutboundFee) GetDynamicMultiplierBasisPoints() string`

GetDynamicMultiplierBasisPoints returns the DynamicMultiplierBasisPoints field if non-nil, zero value otherwise.

### GetDynamicMultiplierBasisPointsOk

`func (o *OutboundFee) GetDynamicMultiplierBasisPointsOk() (*string, bool)`

GetDynamicMultiplierBasisPointsOk returns a tuple with the DynamicMultiplierBasisPoints field if it's non-nil, zero value otherwise
and a boolean to check if the value has been set.

### SetDynamicMultiplierBasisPoints

`func (o *OutboundFee) SetDynamicMultiplierBasisPoints(v string)`

SetDynamicMultiplierBasisPoints sets DynamicMultiplierBasisPoints field to given value.

### HasDynamicMultiplierBasisPoints

`func (o *OutboundFee) HasDynamicMultiplierBasisPoints() bool`

HasDynamicMultiplierBasisPoints returns a boolean if a field has been set.


[[Back to Model list]](../README.md#documentation-for-models) [[Back to API list]](../README.md#documentation-for-api-endpoints) [[Back to README]](../README.md)


