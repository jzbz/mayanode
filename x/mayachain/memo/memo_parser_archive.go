package mayachain

import (
	"fmt"
	"strings"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func (p *parser) getUintV1(idx int, required bool, def uint64) cosmos.Uint {
	p.incRequired(required)
	value, err := cosmos.ParseUint(p.get(idx))
	if err != nil {
		if required || p.get(idx) != "" {
			p.addErr(fmt.Errorf("cannot parse '%s' as an uint: %w", p.get(idx), err))
		}
		return cosmos.NewUint(def)
	}
	return value
}

func (p *parser) getUintArrayBySeparatorV1(idx int, required bool, separator string, def, max cosmos.Uint) []cosmos.Uint {
	p.incRequired(required)
	value := p.get(idx)
	if value == "" {
		return []cosmos.Uint{}
	}
	strArray := strings.Split(value, separator)
	result := make([]cosmos.Uint, 0, len(strArray))
	for _, str := range strArray {
		u, err := cosmos.ParseUint(str)
		if err != nil {
			if required {
				p.addErr(fmt.Errorf("cannot parse '%s' as an uint: %w", str, err))
				return []cosmos.Uint{}
			} else if str == "" {
				u = def
			}
		}
		if !u.Equal(def) && !max.IsZero() && u.GT(max) {
			p.addErr(fmt.Errorf("uint value %s is greater than max value %s", u, max))
		}
		result = append(result, u)
	}
	return result
}

func (p *parser) getUintArrayBySeparatorV121(idx int, required bool, separator string, def, max cosmos.Uint) []cosmos.Uint {
	p.incRequired(required)
	value := p.get(idx)
	if value == "" {
		return []cosmos.Uint{}
	}
	strArray := strings.Split(value, separator)
	result := make([]cosmos.Uint, 0, len(strArray))
	for _, str := range strArray {
		u, err := cosmos.ParseUint(str)
		if err != nil {
			if required {
				p.addErr(fmt.Errorf("cannot parse '%s' as an uint: %w", str, err))
				return []cosmos.Uint{}
			}
			u = def
		}
		if !u.Equal(def) && !max.IsZero() && u.GT(max) {
			p.addErr(fmt.Errorf("uint value %s is greater than max value %s", u, max))
		}
		result = append(result, u)
	}
	return result
}
