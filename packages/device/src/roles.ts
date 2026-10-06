type Platform = 'android' | 'ios' | 'harmony';
export const deviceRoles=['button','textbox','checkbox','radio','switch','link','image','list','text','heading'] as const;
export type DeviceRole=typeof deviceRoles[number];

const androidRoles: Record<string, DeviceRole> = {
  Button: 'button',
  'android.widget.Button': 'button',
  AppCompatButton: 'button',
  'androidx.appcompat.widget.AppCompatButton': 'button',
  MaterialButton: 'button',
  'com.google.android.material.button.MaterialButton': 'button',
  ImageButton: 'button',
  'android.widget.ImageButton': 'button',
  EditText: 'textbox',
  'android.widget.EditText': 'textbox',
  AppCompatEditText: 'textbox',
  'androidx.appcompat.widget.AppCompatEditText': 'textbox',
  TextInputEditText: 'textbox',
  'com.google.android.material.textfield.TextInputEditText': 'textbox',
  RadioButton: 'radio',
  'android.widget.RadioButton': 'radio',
  CheckBox: 'checkbox',
  Checkbox: 'checkbox',
  'android.widget.CheckBox': 'checkbox',
  Switch: 'switch',
  'android.widget.Switch': 'switch',
  SwitchCompat: 'switch',
  'androidx.appcompat.widget.SwitchCompat': 'switch',
  Link: 'link',
  Image: 'image',
  ImageView: 'image',
  'android.widget.ImageView': 'image',
  ScrollView: 'list',
  'android.widget.ScrollView': 'list',
  RecyclerView: 'list',
  'androidx.recyclerview.widget.RecyclerView': 'list',
  ListView: 'list',
  'android.widget.ListView': 'list',
  TextView: 'text',
  'android.widget.TextView': 'text',
  AppCompatTextView: 'text',
  'androidx.appcompat.widget.AppCompatTextView': 'text',
  MaterialTextView: 'text',
  'com.google.android.material.textview.MaterialTextView': 'text',
  CheckedTextView: 'text',
  'android.widget.CheckedTextView': 'text',
};

const iosRoles: Record<string, DeviceRole> = {
  Button: 'button',
  ImageButton: 'button',
  TextField: 'textbox',
  SecureTextField: 'textbox',
  SearchField: 'textbox',
  TextView: 'textbox',
  StaticText: 'text',
  Checkbox: 'checkbox',
  CheckBox: 'checkbox',
  Switch: 'switch',
  Link: 'link',
  Image: 'image',
  ScrollView: 'list',
  CollectionView: 'list',
  Table: 'list',
};

const harmonyRoles: Record<string, DeviceRole> = {
  Scroll: 'list',
  Button: 'button',
  ImageButton: 'button',
  TextInput: 'textbox',
  TextArea: 'textbox',
  Search: 'textbox',
  Text: 'text',
  StaticText: 'text',
  Checkbox: 'checkbox',
  CheckBox: 'checkbox',
  Switch: 'switch',
  Link: 'link',
  Image: 'image',
  ImageView: 'image',
  ScrollView: 'list',
  List: 'list',
  ListView: 'list',
  Collection: 'list',
  CollectionView: 'list',
  Table: 'list',
};
const lookup=(roles:Record<string,DeviceRole>,type:string)=>Object.hasOwn(roles,type)?roles[type]:undefined;

/** Resolve semantics only from a platform's known native class/type vocabulary.
 * Native editability is retained separately and never assigns a role to an
 * unknown class or turns a known Android label into an input unless native data
 * says it is editable. */
export function roleFor(platform: Platform, className: string, editable?: boolean): DeviceRole | undefined {
  if (platform === 'android') {
    if (className === 'TextView' || className === 'android.widget.TextView' ||
        className === 'AppCompatTextView' || className === 'androidx.appcompat.widget.AppCompatTextView' ||
        className === 'MaterialTextView' || className === 'com.google.android.material.textview.MaterialTextView' ||
        className === 'CheckedTextView' || className === 'android.widget.CheckedTextView') {
      return editable === true ? 'textbox' : 'text';
    }
    return lookup(androidRoles,className);
  }
  if (platform === 'ios') {
    const type = className.startsWith('XCUIElementType') ? className.slice('XCUIElementType'.length) : className;
    return lookup(iosRoles,type);
  }
  return lookup(harmonyRoles,className);
}
