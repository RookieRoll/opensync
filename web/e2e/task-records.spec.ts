import { test, expect } from "@playwright/test";
import { createWorld, installMocks } from "./mock";
test("selected running record should update to terminal status",async({page})=>{
 const world=createWorld(); world.tasks=[{...world.tasks[0],id:501,status:1},{...world.tasks[0],id:502,status:2}];
 await installMocks(page,world);
 let finished=false;
 await page.route("**/svr/job?**",route=>{
  const q=new URL(route.request().url()).searchParams;
  if(q.has("current"))return route.fulfill({json:{code:200,data:finished?null:{taskId:501,status:1,createTime:1700000500,duration:12,num:{},size:{},firstSync:null}}});
  return route.fallback();
 });
 await page.goto("/#/home/task?jobId=5");
 const picker=page.locator("#task-files select").first();
 await picker.selectOption("502");await picker.selectOption("501");
 world.tasks[0].status=2; finished=true;
 await expect(page.locator(".history-panel tbody tr").first()).toContainText("成功");
 await expect(picker.locator("option:checked")).toContainText("成功",{timeout:2500});
});
test("completing task must remain selected when history is on page two",async({page})=>{
 const world=createWorld();world.tasks=Array.from({length:11},(_,i)=>({...world.tasks[0],id:501+i,status:i?2:1}));
 await installMocks(page,world);
 let finished=false;
 await page.route("**/svr/job?**",route=>{
  const q=new URL(route.request().url()).searchParams;
  if(q.has("current"))return route.fulfill({json:{code:200,data:finished?null:{taskId:501,status:1,createTime:1700000500,duration:12,num:{},size:{},firstSync:null}}});
  if(q.has("id")){const start=(Number(q.get("pageNum")||1)-1)*10;return route.fulfill({json:{code:200,data:{dataList:world.tasks.slice(start,start+10),count:11}}});}
  return route.fallback();
 });
 await page.goto("/#/home/task?jobId=5");
 const picker=page.locator("#task-files select").first();
 await expect(picker).toHaveValue("501");
 await page.locator(".history-panel").getByRole("button",{name:"下一页",exact:true}).click();
 await expect(page.locator(".history-panel tbody tr")).toHaveCount(1);
 world.tasks[0].status=2;finished=true;
 await expect(page.getByRole("button",{name:"中止任务",exact:true})).toHaveCount(0);
 await expect(picker).toHaveValue("501",{timeout:2500});
});
test("failed record switch must not display previous record files",async({page})=>{
 const world=createWorld();world.tasks=[{...world.tasks[0],id:501},{...world.tasks[0],id:502}];
 let failed=true;
 await installMocks(page,world);
 await page.route("**/svr/job?**",route=>{
  const q=new URL(route.request().url()).searchParams;
  if(q.has("current"))return route.fulfill({json:{code:200,data:null}});
  if(q.get("taskId")==="502")return route.fulfill({json:failed
    ? {code:500,msg:"record read failed",data:null}
    : {code:200,data:{dataList:[{...world.taskItems[0],fileName:"recovered-file.bin"}],count:1,summary:{num:{success:1}},status:2,active:false}}});
  return route.fallback();
 });
 await page.goto("/#/home/task?jobId=5");
 const panel=page.locator("#task-files");const picker=panel.locator("select").first();
 await expect(panel.getByText("file-1.bin",{exact:true})).toBeVisible();
 await picker.selectOption("502");
 await expect(page.getByText("record read failed",{exact:true})).toBeVisible();
 await expect(panel.getByText("file-1.bin",{exact:true})).toHaveCount(0,{timeout:2000});
 await expect(panel.getByText("文件列表加载失败，请点击刷新重试",{exact:true})).toBeVisible();
 failed=false;
 await panel.getByRole("button",{name:"刷新文件列表",exact:true}).click();
 await expect(panel.getByText("recovered-file.bin",{exact:true})).toBeVisible();
});
test("explicitly selected running record updates even outside the current history page",async({page})=>{
 const world=createWorld();world.tasks=Array.from({length:11},(_,i)=>({...world.tasks[0],id:501+i,status:i?2:1}));
 await installMocks(page,world);
 let finished=false;
 await page.route("**/svr/job?**",route=>{
  const q=new URL(route.request().url()).searchParams;
  if(q.has("current"))return route.fulfill({json:{code:200,data:finished?null:{taskId:501,status:1,createTime:1700000500,duration:12,num:{},size:{},firstSync:null}}});
  if(q.has("id")){const start=(Number(q.get("pageNum")||1)-1)*10;return route.fulfill({json:{code:200,data:{dataList:world.tasks.slice(start,start+10),count:11}}});}
  return route.fallback();
 });
 await page.goto("/#/home/task?jobId=5");
 const picker=page.locator("#task-files select").first();
 await expect(picker).toHaveValue("501");
 await picker.selectOption("502"); await picker.selectOption("501");
 await page.locator(".history-panel").getByRole("button",{name:"下一页",exact:true}).click();
 await expect(page.locator(".history-panel tbody tr")).toHaveCount(1);
 world.tasks[0].status=2;finished=true;
 await expect(page.getByRole("button",{name:"中止任务",exact:true})).toHaveCount(0);
 await expect(picker).toHaveValue("501",{timeout:2500});
 await expect(picker.locator("option:checked")).toContainText("成功");
});
