import { Icon as Iconify } from "@iconify/react";
import monitor from "@iconify-icons/ep/data-analysis";
import folder from "@iconify-icons/ep/folder-opened";
import bell from "@iconify-icons/ep/bell";
import setting from "@iconify-icons/ep/setting";
import plus from "@iconify-icons/ep/plus";
import play from "@iconify-icons/ep/video-play";
import check from "@iconify-icons/ep/circle-check";
import stop from "@iconify-icons/ep/circle-close";
import link from "@iconify-icons/ep/link";
import refresh from "@iconify-icons/ep/refresh-right";
import up from "@iconify-icons/ep/arrow-up";
import down from "@iconify-icons/ep/arrow-down";
import back from "@iconify-icons/ep/back";
import view from "@iconify-icons/ep/view";
import edit from "@iconify-icons/ep/edit";
import remove from "@iconify-icons/ep/delete";
import user from "@iconify-icons/ep/user-filled";
import fold from "@iconify-icons/ep/fold";
import expand from "@iconify-icons/ep/expand";
import sunny from "@iconify-icons/ep/sunny";
import moon from "@iconify-icons/ep/moon";
import close from "@iconify-icons/ep/close";
import lock from "@iconify-icons/ep/lock";
import operation from "@iconify-icons/ep/operation";
import expandRows from "@iconify-icons/ep/d-arrow-right";
import chevron from "@iconify-icons/ep/arrow-right";
import folderAdd from "@iconify-icons/ep/folder-add";
import search from "@iconify-icons/ep/search";
import zoomIn from "@iconify-icons/ep/zoom-in";
import zoomOut from "@iconify-icons/ep/zoom-out";
import aim from "@iconify-icons/ep/aim";
import clock from "@iconify-icons/ep/clock";
import key from "@iconify-icons/ep/key";
import upload from "@iconify-icons/ep/upload-filled";
import pointer from "@iconify-icons/ep/pointer";

const icons = { monitor, folder, folderAdd, search, bell, setting, plus, play, check, stop, link, refresh, up, down, back, view, edit, remove, user, fold, expand, sunny, moon, close, lock, operation, expandRows, chevron, zoomIn, zoomOut, aim, clock, key, upload, pointer };
export type IconName = keyof typeof icons;

// Bundle the original Element icon data so rendering never needs an icon API.
export function Icon({ name, className }: { name: IconName; className?: string }) {
  return <Iconify icon={icons[name]} className={className ? `ui-icon ${className}` : "ui-icon"} aria-hidden="true" />;
}
