// Public ArkUI types define TextInput, TextArea and Search as text editors.
// Literal paste and bounded key operations are owned by NativeExecutor.
// Custom roles and Web AX classes provide no such editable-type fact.
export function nativeEditable(type: string): boolean | undefined {
  switch (type) {
    case 'TextInput': case 'TextArea': case 'Search': return true;
    case 'Column': case 'Row': case 'Stack': case 'Flex': case 'RelativeContainer':
    case 'List': case 'Grid': case 'ListItem': case 'GridItem': case 'Scroll':
    case 'Text': case 'Button': case 'Image': case 'Blank': case 'Divider':
    case 'Progress': case 'Slider': case 'Checkbox': case 'Radio': case 'Toggle':
      return false;
    default: return undefined;
  }
}
