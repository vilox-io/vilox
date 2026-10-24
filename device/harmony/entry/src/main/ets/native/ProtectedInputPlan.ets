import keyCode from '@ohos.multimodalInput.keyCode';

export interface ProtectedKeyStroke { code: number; shift: boolean; }
// Every key retains its own full target guard and durable dispatch boundary.
// Bound those reads as well as effects; never fall back to a clipboard path.
export const MAX_PROTECTED_KEY_CHARACTERS: number = 128;

// Match SysUiController::GetCharKeyCode and its SingleKeySymbalMap /
// MultiKeySymbalMap. Only printable ASCII is supported. Build the entire plan
// before any native request so an unsupported suffix cannot partially type.
export function protectedKeyPlan(text: string): Array<ProtectedKeyStroke> | undefined {
  if (text.length > MAX_PROTECTED_KEY_CHARACTERS) { return undefined; }
  const plain = " `[]\\,;'/*-.=";
  const plainCodes: Array<number> = [keyCode.KeyCode.KEYCODE_SPACE, keyCode.KeyCode.KEYCODE_GRAVE,
    keyCode.KeyCode.KEYCODE_LEFT_BRACKET, keyCode.KeyCode.KEYCODE_RIGHT_BRACKET, keyCode.KeyCode.KEYCODE_BACKSLASH,
    keyCode.KeyCode.KEYCODE_COMMA, keyCode.KeyCode.KEYCODE_SEMICOLON, keyCode.KeyCode.KEYCODE_APOSTROPHE,
    keyCode.KeyCode.KEYCODE_SLASH, keyCode.KeyCode.KEYCODE_NUMPAD_MULTIPLY, keyCode.KeyCode.KEYCODE_MINUS,
    keyCode.KeyCode.KEYCODE_PERIOD, keyCode.KeyCode.KEYCODE_EQUALS];
  const shifted = '~!@#$%^&()+_:"<>?{}|';
  const shiftedCodes: Array<number> = [keyCode.KeyCode.KEYCODE_GRAVE, keyCode.KeyCode.KEYCODE_1,
    keyCode.KeyCode.KEYCODE_2, keyCode.KeyCode.KEYCODE_3, keyCode.KeyCode.KEYCODE_4, keyCode.KeyCode.KEYCODE_5,
    keyCode.KeyCode.KEYCODE_6, keyCode.KeyCode.KEYCODE_7, keyCode.KeyCode.KEYCODE_9, keyCode.KeyCode.KEYCODE_0,
    keyCode.KeyCode.KEYCODE_EQUALS, keyCode.KeyCode.KEYCODE_MINUS, keyCode.KeyCode.KEYCODE_SEMICOLON,
    keyCode.KeyCode.KEYCODE_APOSTROPHE, keyCode.KeyCode.KEYCODE_COMMA, keyCode.KeyCode.KEYCODE_PERIOD,
    keyCode.KeyCode.KEYCODE_SLASH, keyCode.KeyCode.KEYCODE_LEFT_BRACKET, keyCode.KeyCode.KEYCODE_RIGHT_BRACKET,
    keyCode.KeyCode.KEYCODE_BACKSLASH];
  const result: Array<ProtectedKeyStroke> = [];
  for (let index = 0; index < text.length; index++) {
    const value = text.charCodeAt(index);
    let code: number;
    let shift = false;
    if (value >= 97 && value <= 122) { code = keyCode.KeyCode.KEYCODE_A + value - 97; }
    else if (value >= 65 && value <= 90) { code = keyCode.KeyCode.KEYCODE_A + value - 65; shift = true; }
    else if (value >= 48 && value <= 57) { code = keyCode.KeyCode.KEYCODE_0 + value - 48; }
    else {
      const character = text.charAt(index);
      const single = plain.indexOf(character);
      const combined = shifted.indexOf(character);
      if (single >= 0) { code = plainCodes[single]; }
      else if (combined >= 0) { code = shiftedCodes[combined]; shift = true; }
      else { return undefined; }
    }
    result.push({ code: code, shift: shift });
  }
  return result;
}
