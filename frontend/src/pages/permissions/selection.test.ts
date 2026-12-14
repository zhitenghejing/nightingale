import { mergeSelection, visibleGroups } from './selection';

const data = [
  {name:'Archives',cname:'档案',ops:[
    {name:'/archives',cname:'查看',business:true,level:'view'},
    {name:'/archives/add',cname:'新增',business:true,level:'create'},
  ]},
  {name:'Organization',cname:'人员组织',ops:[{name:'/users',cname:'人员',business:false,level:'administration'}]},
];

it('keeps grants outside a filtered view and ignores parent keys',()=>{
  const groups=visibleGroups(data,'档案','view');
  expect(groups[0].ops).toHaveLength(1);
  expect(mergeSelection(['/archives/add'],groups,['Archives','/archives'],false)).toEqual(['/archives/add','/archives']);
  expect(mergeSelection(['/archives/add','/archives'],groups,[],false)).toEqual(['/archives/add']);
  expect(visibleGroups(data,'/archives/ADD','')).toHaveLength(1);
});
it('site presets cannot select administrative grants',()=>{
  expect(mergeSelection([],data,['/archives','/users'],true)).toEqual(['/archives']);
  expect(mergeSelection([],data,['/archives','/users'],false)).toEqual(['/archives','/users']);
});
