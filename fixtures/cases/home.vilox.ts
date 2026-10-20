import{test,expect,fixture,data}from'@vilox/wright';
const account=fixture('account',async({backend,row},use)=>{const user=await backend.post<{id:string;username:string;displayName:string}>('/qa/users',{tier:row?.tier??'basic',displayName:'林同学',password:'fixture-only'});try{await use(user)}finally{await backend.delete('/qa/users/'+user.id)}});
test('首页姓名',{requires:{'首页姓名':'ui'}},async({app,ui})=>{await app.launch();await ui.tap({id:"login"});await expect.ui('首页姓名',{id:'greeting'}).toHaveText('你好，林同学')});
test.each(data.csv('data/tiers.csv'))('等级 $tier 的徽章',{requires:{'徽章':'ui'}},async({app,row,use})=>{await use(account);await app.launch();await expect.ui('徽章',{id:'badge'}).toHaveText(row?.label??'')});
