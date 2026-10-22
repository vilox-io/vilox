// Public UiTest Component.inputText/clearText explicitly support TextInput.
// Other inputs (including TextArea/Search) have no native editable accessor in
// this SDK; their editability remains unknown instead of inferred from role.
export function nativeEditable(type: string): boolean | undefined {
  switch (type) {
    case 'TextInput': return true;
    case 'Column': case 'Row': case 'Stack': case 'Flex': case 'RelativeContainer':
    case 'List': case 'Grid': case 'ListItem': case 'GridItem': case 'Scroll':
    case 'Text': case 'Button': case 'Image': case 'Blank': case 'Divider':
    case 'Progress': case 'Slider': case 'Checkbox': case 'Radio': case 'Toggle':
      return false;
    default: return undefined;
  }
}
