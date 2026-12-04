import { expect, test } from "@playwright/test";
import { createWorld, installMocks } from "./mock";

test("large file lists request pages, preserve expansion during refresh, and keep global counts", async ({ page }) => {
 const world=createWorld();
 world.tasks[0].status=1;
 world.taskItems=Array.from({length:225},(_,i)=>({id:i+1,fileName:"file-"+String(i).padStart(4,"0"),srcPath:"/source/"+i,dstPath:"/target/"+i,type:0,fileSize:100,status:i<200?2:7,progress:100}));
 await installMocks(page,world);
 await page.goto("/#/home/task?jobId=5");
 const panel=page.locator("#task-files");
 await expect(panel.locator("tbody > tr")).toHaveCount(50);
 await panel.getByRole("button",{name:"下一页",exact:true}).click();
 await expect(panel.getByText("file-0050",{exact:true})).toBeVisible();
 await panel.getByRole("button",{name:"展开",exact:true}).first().click();
 await expect(panel.locator(".task-file-expanded")).toHaveCount(1);
 const requests=world.requests.filter(r=>r.query.files);
 await expect.poll(()=>world.requests.filter(r=>r.query.files).length).toBeGreaterThan(requests.length);
 await expect(panel.getByText("file-0050",{exact:true})).toBeVisible();
 await expect(panel.locator(".task-file-expanded")).toHaveCount(1);
 await panel.getByRole("tab",{name:"失败 25",exact:true}).click();
 await expect(panel.locator("tbody > tr")).toHaveCount(25);
 await panel.getByRole("textbox").fill("file-022");
 await expect(panel.locator("tbody > tr")).toHaveCount(5);
 await expect(panel.getByRole("tab",{name:"成功 200",exact:true})).toBeVisible();
 expect(world.requests.filter(r=>r.query.files).every(r=>Number(r.query.pageSize)<=100)).toBeTruthy();
});
