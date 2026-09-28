export function roleFor(className:string):string|undefined{
 const name=className.split('.').at(-1)?.replace(/^XCUIElementType/,'').toLowerCase();
 if(['button','imagebutton'].includes(name??''))return 'button';
 if(['edittext','textfield','securetextfield','searchfield','textview'].includes(name??''))return 'textbox';
 if(['checkbox'].includes(name??''))return 'checkbox';
 if(['switch','switchcompat'].includes(name??''))return 'switch';
 if(name==='link')return 'link';
 if(['image','imageview'].includes(name??''))return 'image';
 if(['scrollview','recyclerview','collectionview','table'].includes(name??''))return 'list';
 return undefined;
}
