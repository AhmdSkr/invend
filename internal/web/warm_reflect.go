package web

import (
	"reflect"
	"time"
)

// pageTypes holds one empty value of every page, the roots of warmReflect.
var pageTypes = []page{
	accountPage{}, auditEffectsPage{}, auditPage{}, currencyPage{},
	documentHistoryPage{}, documentVersionPage{}, errorPage{}, homePage{},
	itemFormPage{}, itemHistoryPage{}, itemPage{}, itemVersionPage{},
	itemsPage{}, keyPage{}, purchaseConfirmPage{}, purchaseFormPage{},
	purchasePage{}, purchaseReturnFormPage{}, purchaseReturnPage{}, purchasesPage{},
	refundFormPage{}, refundPage{}, reportPage{}, reportPrintPage{},
	reportsPage{}, saleFormPage{}, salePage{}, salesPage{},
	setupPage{}, signInPage{}, stocktakeFormPage{}, stocktakePage{},
	stocktakesPage{}, tokenPage{}, userTokensPage{}, usersPage{},
	wasteFormPage{}, wastePage{}, wastesPage{},
}

// warmReflect fills two caches inside reflect before anything renders: the
// function types that FuncOf builds when a method is looked up, and the call
// layouts built on the first call of each signature and receiver. Filled for
// the first time by concurrent page renders, they are reported as data races.
//
// It calls the methods the templates can reach, on empty values, because only
// a real call builds a call layout. A method added to a reachable type runs at
// program start, so it must not block, start work or change anything outside
// its receiver when the receiver is empty.
func warmReflect() struct{} {
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		if seen[t] {
			return
		}
		seen[t] = true
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Chan:
			walk(t.Elem())
		case reflect.Map:
			walk(t.Key())
			walk(t.Elem())
		case reflect.Struct:
			for i := range t.NumField() {
				walk(t.Field(i).Type)
			}
		case reflect.Func:
			for i := range t.NumIn() {
				walk(t.In(i))
			}
			for i := range t.NumOut() {
				walk(t.Out(i))
			}
		}
		// Type.Method is what fills FuncOf's cache; the type of a method
		// taken from a Value does not.
		for i := range t.NumMethod() {
			walk(t.Method(i).Type)
		}
		if t.Kind() == reflect.Interface {
			return
		}
		var v reflect.Value
		if t.Kind() == reflect.Pointer {
			v = reflect.New(t.Elem())
		} else {
			walk(reflect.PointerTo(t))
			// Addressable, and still of the value type as the receiver.
			v = reflect.New(t).Elem()
		}
		for i := range v.NumMethod() {
			callEmpty(v.Method(i))
		}
	}
	for _, p := range pageTypes {
		walk(reflect.TypeOf(p))
	}

	// One function of each signature the templates can call by name. The
	// closures in newRenderer are out of reach, so same-signature ones stand
	// in for them.
	for _, f := range []any{
		siteStatic.url, when, purchaseNumber, saleNumber,
		func(time.Time) string { return "" }, // rfc3339, fullWhen
		func() int { return 0 },              // year
		// The built-in functions and the escapers html/template adds.
		func(...any) string { return "" },
		func(string, ...any) string { return "" },
		func(reflect.Value) bool { return false },
		func(reflect.Value) (int, error) { return 0, nil },
		func(reflect.Value, reflect.Value) (bool, error) { return false, nil },
		func(reflect.Value, ...reflect.Value) (bool, error) { return false, nil },
		func(reflect.Value, ...reflect.Value) reflect.Value { return reflect.Value{} },
		func(reflect.Value, ...reflect.Value) (reflect.Value, error) { return reflect.Value{}, nil },
		func(string, reflect.Value, ...reflect.Value) (reflect.Value, error) { return reflect.Value{}, nil },
	} {
		callEmpty(reflect.ValueOf(f))
	}
	return struct{}{}
}

// callEmpty calls f with zero arguments, leaving out any variadic ones. A
// method on an empty value may well panic; its call layout is built by then,
// so the panic is dropped.
func callEmpty(f reflect.Value) {
	defer func() { _ = recover() }()
	t := f.Type()
	n := t.NumIn()
	if t.IsVariadic() {
		n--
	}
	in := make([]reflect.Value, n)
	for i := range in {
		in[i] = reflect.Zero(t.In(i))
	}
	f.Call(in)
}
