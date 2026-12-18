package catalog

import (
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const choiceInputs = `input[type="radio"], input[type="checkbox"]`

// optionValues collects the distinct values of one product option in page order.
type optionValues struct {
	values []string
	seen   map[string]bool
}

func newOptionValues() *optionValues {
	return &optionValues{values: make([]string, 0), seen: make(map[string]bool)}
}

// add reports whether raw was a new value.
func (o *optionValues) add(raw string) bool {
	value := SanitizeCommerceField(raw, 120)
	if value == "" || o.seen[value] {
		return false
	}
	o.seen[value] = true
	o.values = append(o.values, value)
	return true
}

// addSelect leaves out entries with an empty value: those are prompts such as "Choose a size".
func (o *optionValues) addSelect(entries []*extract.HTMLNode) {
	for _, entry := range entries {
		if value, ok := entry.Attr("value"); ok && strings.TrimSpace(value) == "" {
			continue
		}
		o.add(entry.Text())
	}
}

// choiceText reads the label of a choice. A colour swatch has no text, only a title.
func choiceText(label *extract.HTMLNode) string {
	return firstNonEmptyCommerce(
		label.Text(),
		label.AttrOrEmpty("title"),
		label.AttrOrEmpty("aria-label"),
		label.AttrOf("span", "title"),
		label.AttrOf("span", "aria-label"),
	)
}

func optionName(raw string) string {
	return SanitizeCommerceField(strings.TrimSuffix(strings.TrimSpace(raw), ":"), 120)
}

// bigCommerceOptions reads the options of a Stencil add-to-cart form.
func bigCommerceOptions(form *extract.HTMLNode) []CatalogOption {
	options := make([]CatalogOption, 0)
	if form == nil {
		return options
	}
	var used []*extract.HTMLNode
	for _, node := range form.Select("[data-product-attribute], [data-product-option-change], .form-field, fieldset", 24) {
		if isOptionGroup(node) || isInsideAny(node, used) {
			continue
		}
		if option, ok := newOptionField(node).read(); ok {
			options = append(options, option)
			used = append(used, node)
		}
	}
	if len(options) == 0 {
		return bigCommerceSelectOptions(form)
	}
	return options
}

// isOptionGroup reports that the node wraps the fields of several options.
func isOptionGroup(node *extract.HTMLNode) bool {
	if _, ok := node.Attr("data-product-option-change"); ok && node.First("[data-product-attribute], .form-field, fieldset") != nil {
		return true
	}
	return len(node.Select("[data-product-attribute], fieldset", 2)) >= 2
}

func isInsideAny(node *extract.HTMLNode, parents []*extract.HTMLNode) bool {
	for _, parent := range parents {
		if node.IsDescendantOf(parent) {
			return true
		}
	}
	return false
}

// bigCommerceSelectOptions serves themes without option containers: each select names its option in a label elsewhere.
func bigCommerceSelectOptions(form *extract.HTMLNode) []CatalogOption {
	options := make([]CatalogOption, 0)
	labels := form.Select("label", 40)
	for _, sel := range form.Select(`select[name^="attribute"]`, 16) {
		name := ""
		if id := strings.TrimSpace(sel.AttrOrEmpty("id")); id != "" {
			for _, label := range labels {
				if strings.TrimSpace(label.AttrOrEmpty("for")) == id {
					name = label.Text()
					break
				}
			}
		}
		if strings.TrimSpace(name) == "" {
			name = firstNonEmptyCommerce(sel.AttrOrEmpty("aria-label"), sel.AttrOrEmpty("title"))
		}
		if name = optionName(name); name == "" {
			continue
		}
		values := newOptionValues()
		values.addSelect(sel.Select("option", 40))
		if len(values.values) > 0 {
			options = append(options, CatalogOption{Name: name, Values: values.values})
		}
	}
	return options
}

// optionField is the container of one option in the form.
type optionField struct {
	node      *extract.HTMLNode
	labels    []*extract.HTMLNode
	inputs    []*extract.HTMLNode          // radio buttons and checkboxes
	inputByID map[string]*extract.HTMLNode // the same inputs
	nameLabel int                          // index of the label that names the option, or -1

	values  *optionValues
	matched map[any]bool // inputs and labels that have given a value
}

func newOptionField(node *extract.HTMLNode) *optionField {
	f := &optionField{
		node:      node,
		labels:    node.Select("label", 40),
		inputs:    node.Select(choiceInputs, 40),
		inputByID: make(map[string]*extract.HTMLNode),
		nameLabel: -1,
		values:    newOptionValues(),
		matched:   make(map[any]bool),
	}
	for _, input := range f.inputs {
		if id := strings.TrimSpace(input.AttrOrEmpty("id")); id != "" {
			f.inputByID[id] = input
		}
	}
	return f
}

func (f *optionField) read() (CatalogOption, bool) {
	name := optionName(f.name())
	if name == "" {
		return CatalogOption{}, false
	}
	f.values.addSelect(f.node.Select("select option", 40))
	for _, label := range f.node.Select("label.form-option, label.form-radio-label", 40) {
		f.values.add(choiceText(label))
	}
	if len(f.values.values) == 0 {
		f.addLabelledInputs()
		f.addSelfDescribedInputs()
		f.addFollowingLabels()
	}
	return CatalogOption{Name: name, Values: f.values.values}, len(f.values.values) > 0
}

func paddedClass(node *extract.HTMLNode) string {
	return " " + strings.ToLower(strings.TrimSpace(node.AttrOrEmpty("class"))) + " "
}

func (f *optionField) name() string {
	if len(f.inputs) > 0 {
		if name := strings.TrimSpace(f.node.Text("legend")); name != "" {
			return name
		}
	}
	if name := f.firstNameLabel(true); name != "" {
		return name
	}
	if name := f.node.Text("legend"); strings.TrimSpace(name) != "" {
		return name
	}
	if name := f.firstNameLabel(false); name != "" {
		return name
	}
	if sel := f.node.First("select"); sel != nil {
		return firstNonEmptyCommerce(sel.AttrOrEmpty("aria-label"), sel.AttrOrEmpty("title"))
	}
	return ""
}

func (f *optionField) firstNameLabel(formLabelsOnly bool) string {
	for i, label := range f.labels {
		if formLabelsOnly && !strings.Contains(paddedClass(label), " form-label ") || f.isChoiceLabel(label) {
			continue
		}
		if text := strings.TrimSpace(label.Text()); text != "" {
			f.nameLabel = i
			return text
		}
	}
	return ""
}

// isChoiceLabel reports that the label belongs to one value rather than to the option.
func (f *optionField) isChoiceLabel(label *extract.HTMLNode) bool {
	class := paddedClass(label)
	for _, name := range []string{" form-option ", " form-radio-label ", " form-checkbox-label ", " form-radio ", " form-checkbox "} {
		if strings.Contains(class, name) {
			return true
		}
	}
	return label.First("input") != nil || f.inputByID[strings.TrimSpace(label.AttrOrEmpty("for"))] != nil
}

// addLabelledInputs reads labels that wrap an input or point to one.
func (f *optionField) addLabelledInputs() {
	for i, label := range f.labels {
		if i == f.nameLabel {
			continue
		}
		target := f.inputByID[strings.TrimSpace(label.AttrOrEmpty("for"))]
		wrapped := label.Select(choiceInputs, 4)
		if len(wrapped) == 0 && target == nil {
			continue
		}
		f.values.add(choiceText(label))
		f.matched[label.NodeKey()] = true
		for _, input := range wrapped {
			f.matched[input.NodeKey()] = true
		}
		if target != nil {
			f.matched[target.NodeKey()] = true
		}
	}
}

func (f *optionField) isComplete() bool { return len(f.values.values) >= len(f.inputs) }

// addSelfDescribedInputs reads inputs that carry their label in an attribute.
func (f *optionField) addSelfDescribedInputs() {
	if f.isComplete() {
		return
	}
	for _, input := range f.inputs {
		if f.matched[input.NodeKey()] {
			continue
		}
		text := firstNonEmptyCommerce(input.AttrOrEmpty("data-label"), input.AttrOrEmpty("aria-label"), input.AttrOrEmpty("title"))
		if SanitizeCommerceField(text, 120) != "" {
			f.matched[input.NodeKey()] = true
			f.values.add(text)
		}
	}
}

// addFollowingLabels pairs each input that is left with the label after it. Only a legend makes this safe: without one,
// such a label could be the name of the option.
func (f *optionField) addFollowingLabels() {
	if f.isComplete() || strings.TrimSpace(f.node.Text("legend")) == "" {
		return
	}
	waiting := false
	for _, node := range f.node.Select("label, "+choiceInputs, 120) {
		if node.Tag() == "input" {
			waiting = !f.matched[node.NodeKey()]
			continue
		}
		if waiting && !f.matched[node.NodeKey()] && strings.TrimSpace(node.AttrOrEmpty("for")) == "" && f.values.add(node.Text()) {
			waiting = false
		}
	}
}
