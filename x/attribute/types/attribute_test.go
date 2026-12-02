package types

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
)

type AttributeTestSuite struct {
	suite.Suite
}

func TestAttributeTestSuite(t *testing.T) {
	suite.Run(t, new(AttributeTestSuite))
}

func (s *AttributeTestSuite) TestAttributeValidateBasic() {
	cases := map[string]struct {
		attribute Attribute
		errValue  string
	}{
		"should fail to validate basic attribute empty name": {
			attribute: Attribute{
				Name:          "",
				Value:         []byte("string value"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_String,
			},
			errValue: "invalid name: empty",
		},
		"should fail to validate basic attribute value is nil": {
			attribute: Attribute{
				Name:          "value",
				Value:         nil,
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_String,
			},
			errValue: "invalid value: nil",
		},
		"should fail to validate basic attribute invalid address": {
			attribute: Attribute{
				Name:          "name",
				Value:         []byte("string value"),
				Address:       "not an address",
				AttributeType: AttributeType_String,
			},
			errValue: "invalid attribute address: must be either an account address or scope metadata address: \"not an address\"",
		},
		"should fail to validate basic attribute invalid type": {
			attribute: Attribute{
				Name:          "type",
				Value:         []byte("string value"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: -100,
			},
			errValue: "invalid attribute type",
		},
		"should fail to validate basic attribute invalid type unspecified": {
			attribute: Attribute{
				Name:          "type",
				Value:         []byte("string value"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Unspecified,
			},
			errValue: "invalid attribute type",
		},
		"should fail to validate basic attribute invalid value for type uuid": {
			attribute: Attribute{
				Name:          "uuid",
				Value:         []byte("string value"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_UUID,
			},
			errValue: "invalid attribute value for assigned type: ATTRIBUTE_TYPE_UUID",
		},
		"should succeed to validate basic attribute for type uuid": {
			attribute: Attribute{
				Name:          "uuid",
				Value:         []byte("91978ba2-5f35-459a-86a7-feca1b0512e0"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_UUID,
			},
		},
		"should fail to validate basic attribute invalid value for type json": {
			attribute: Attribute{
				Name:          "json",
				Value:         []byte("{"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_JSON,
			},
			errValue: "invalid attribute value for assigned type: ATTRIBUTE_TYPE_JSON",
		},
		"should succeed to validate basic attribute for type json": {
			attribute: Attribute{
				Name:          "json",
				Value:         []byte("{}"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_JSON,
			},
		},
		"should fail to validate basic attribute invalid value for type uri": {
			attribute: Attribute{
				Name:          "uri",
				Value:         []byte("not uri"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Uri,
			},
			errValue: "invalid attribute value for assigned type: ATTRIBUTE_TYPE_URI",
		},
		"should succeed to validate basic attribute for type uri": {
			attribute: Attribute{
				Name:          "uri",
				Value:         []byte("ftp://www.this-is-uri.com"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Uri,
			},
		},
		"should fail to validate basic attribute invalid value for type int": {
			attribute: Attribute{
				Name:          "int",
				Value:         []byte("not an int"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Int,
			},
			errValue: "invalid attribute value for assigned type: ATTRIBUTE_TYPE_INT",
		},
		"should fail to validate basic attribute type int too long": {
			attribute: Attribute{
				Name:          "int",
				Value:         []byte(strings.Repeat("1", maxNumberLen+1)),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Int,
			},
			errValue: "invalid attribute value for assigned type: ATTRIBUTE_TYPE_INT",
		},
		"should succeed to validate basic attribute for type int": {
			attribute: Attribute{
				Name:          "int",
				Value:         []byte("406"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Int,
			},
		},
		"should succeed to validate basic attribute for type int with max length": {
			attribute: Attribute{
				Name:          "int",
				Value:         []byte(strings.Repeat("3", maxNumberLen)),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Int,
			},
		},
		"should fail to validate basic attribute invalid value for type float": {
			attribute: Attribute{
				Name:          "float",
				Value:         []byte("not a float"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Float,
			},
			errValue: "invalid attribute value for assigned type: ATTRIBUTE_TYPE_FLOAT",
		},
		"should fail to validate basic attribute type float too long": {
			attribute: Attribute{
				Name:          "float",
				Value:         []byte("12." + strings.Repeat("1", maxNumberLen-2)),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Float,
			},
			errValue: "invalid attribute value for assigned type: ATTRIBUTE_TYPE_FLOAT",
		},
		"should succeed to validate basic attribute for type float": {
			attribute: Attribute{
				Name:          "float",
				Value:         []byte("3.14"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Float,
			},
		},
		"should succeed to validate basic attribute for type float with max length": {
			attribute: Attribute{
				Name:          "float",
				Value:         []byte("12." + strings.Repeat("1", maxNumberLen-3)),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Float,
			},
		},
		"should succeed to validate basic attribute for type proto": {
			attribute: Attribute{
				Name:          "proto",
				Value:         []byte("Treat proto as just a special tag for bytes"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Proto,
			},
		},
		"should succeed to validate basic attribute for type bytes": {
			attribute: Attribute{
				Name:          "bytes",
				Value:         []byte("there will be bytes"),
				Address:       "cosmos1v57fx2l2rt6ehujuu99u2fw05779m5e2ux4z2h",
				AttributeType: AttributeType_Bytes,
			},
		},
	}

	for n, tc := range cases {
		s.Run(n, func() {
			err := tc.attribute.ValidateBasic()
			if len(tc.errValue) > 0 {
				s.Require().EqualError(err, tc.errValue, "attribute.ValidateBasic()")
			} else {
				s.Require().NoError(err, "attribute.ValidateBasic()")
			}
		})
	}
}
