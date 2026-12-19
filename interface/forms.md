# Forms in MemQL Interface

A generated screen declares fields and actions on a step. The shared flow in
`web/app/src/flow/flow.ts` checks the fields before calling the action. Rules
live in `web/app/src/flow/forms.ts`. A look or arrangement can change where
a control appears without changing its rules.

## Declaring a form

The following step collects a required title and an optional contact address.

```json
{
  "id": "edit",
  "title": "Edit details",
  "fields": [
    { "id": "title", "label": "Title", "kind": "text", "required": true },
    { "id": "contact", "label": "Contact email", "kind": "email", "required": false }
  ],
  "submit": "save",
  "actions": [
    { "id": "save", "label": "Save", "weight": "primary", "does": "saveDetails" },
    { "id": "cancel", "label": "Cancel", "weight": "quiet", "does": "cancel" }
  ]
}
```

- `submit` names the action ID. Omit it to use the primary action. Set it explicitly if visual emphasis and submission differ. Back and Cancel stay available. Enter in a text field activates the offered submit action.
- A required text box rejects missing input and whitespace alone. A blank optional field is accepted. A supplied value must pass its kind and any declared constraint. Email checks syntax locally without identifying accounts. A code uses digits.
- A text field may name a `validation` rule. The supported names are `settingName`, `publicValue`, `hostname` and `storeId`. A new rule needs a named entry in the screen contract, the browser reader and the shared checker. Never send executable expressions in screen data.
- A choice checks membership in the offered options. An explicitly selected option with an empty ID can represent an inherited setting. A choice with its own `does` takes effect independently. An unrelated action does not wait on it.

## Drawing feedback

Connect an interactive screen through `show` and implement the drawing's
`fieldErrors` callback. The browser renderer keeps the draft in the controls,
shows the messages next to their fields, preserves hints, focuses the first
invalid control and clears the feedback on correction. Inline validation
does not start a request or consume a retry. Keep the service's own checks
for authorization, validation and any refusal that requires server state.
