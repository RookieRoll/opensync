import { t } from "@/i18n";

export const taskItemStatusKeys = [
  "taskItemStatus.waiting",
  "taskItemStatus.running",
  "taskItemStatus.success",
  "taskItemStatus.canceling",
  "taskItemStatus.canceled",
  "taskItemStatus.retryError",
  "taskItemStatus.failing",
  "taskItemStatus.failed",
  "taskItemStatus.waitRetry",
  "taskItemStatus.beforeRetry",
];

export default function taskItemStatus(value) {
  const key = taskItemStatusKeys[value];
  return key ? t(key) : "--";
}
