package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yutachaos/kube-job-notifier/pkg/monitoring"
	"github.com/yutachaos/kube-job-notifier/pkg/notification"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	batchesinformers "k8s.io/client-go/informers/batch/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	batcheslisters "k8s.io/client-go/listers/batch/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/record"
	"k8s.io/klog"
)

const (
	controllerAgentName = "cronjob-controller"
	searchLabel         = "controller-uid"

	logModeAnnotationName = "kube-job-notifier/log-mode"
)

type logMode int

const (
	ownerContainer logMode = iota
	podOnly
	podContainers
)

var serverStartTime time.Time

// Controller is Kubernetes Controller struct
type Controller struct {
	jobsLister batcheslisters.JobLister
	jobsSynced cache.InformerSynced
	recorder   record.EventRecorder
}

// NewController returns a new controller
func NewController(
	kubeclientset kubernetes.Interface,
	jobInformer batchesinformers.JobInformer) *Controller {

	utilruntime.Must(scheme.AddToScheme(scheme.Scheme))
	eventBroadcaster := record.NewBroadcaster()
	eventBroadcaster.StartLogging(klog.Infof)
	eventBroadcaster.StartRecordingToSink(&typedcorev1.EventSinkImpl{Interface: kubeclientset.CoreV1().Events("")})
	recorder := eventBroadcaster.NewRecorder(scheme.Scheme, corev1.EventSource{Component: controllerAgentName})

	controller := &Controller{
		jobsLister: jobInformer.Lister(),
		jobsSynced: jobInformer.Informer().HasSynced,
		recorder:   recorder,
	}
	serverStartTime = time.Now().Local()
	var notifiedJobs sync.Map

	notifications, err := notification.NewNotifications()
	if err != nil {
		klog.Fatalf("Error creating notifications: %s", err)
	}
	subscriptions := monitoring.NewSubscription()
	datadogSubscription := subscriptions["datadog"]

	regexEnv := os.Getenv("CRONJOB_REGEX")
	var regex *regexp.Regexp
	if regexEnv != "" {
		regex = regexp.MustCompile(regexEnv)
	}

	klog.Info("Setting event handlers")
	jobInformer.Informer().AddEventHandler(asyncHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(new any) {
			newJob := new.(*batchv1.Job)
			klog.Infof("Job added: %v", newJob.Status)

			cronJob := getCronJobNameFromOwnerReferences(newJob)

			if regex != nil && !regex.MatchString(cronJob) {
				return
			}

			if newJob.CreationTimestamp.Sub(serverStartTime).Seconds() < 0 {
				return
			}

			if v, ok := notifiedJobs.Load(newJob.UID); ok && v.(bool) {
				return
			}

			klog.Infof("Job started: %v", newJob.Status)

			jobPod, err := waitForJobPod(kubeclientset, newJob)
			if err != nil {
				klog.Errorf("Get pods failed: %v", err)
				return
			}

			err = waitForPodRunning(kubeclientset, jobPod)
			if err != nil {
				klog.Errorf("Error waiting for pod to become running: %v", jobPod)
				return
			}

			klog.Infof("Job started: %v", newJob.Status)
			messageParam := notification.MessageTemplateParam{
				JobName:     newJob.Name,
				CronJobName: cronJob,
				Namespace:   newJob.Namespace,
				StartTime:   newJob.Status.StartTime,
				Annotations: newJob.Spec.Template.Annotations,
			}
			for name, n := range notifications {
				if err := n.NotifyStart(messageParam); err != nil {
					klog.Errorf("Failed %s notification: %v", name, err)
				}
			}

			klog.V(4).Infof("Job %s: Start notification sent, waiting for completion", newJob.Name)
		},
		UpdateFunc: func(old, new any) {
			newJob := new.(*batchv1.Job)
			oldJob := old.(*batchv1.Job)

			klog.Infof("oldJob.Status:%v", oldJob.Status)
			klog.Infof("newJob.Status:%v", newJob.Status)

			cronJobName := getCronJobNameFromOwnerReferences(newJob)

			if regex != nil && !regex.MatchString(cronJobName) {
				return
			}

			newSucceeded, newFailed := jobFinishedTransition(oldJob, newJob)
			if !newSucceeded && !newFailed {
				klog.V(4).Infof("Job %s: Not finished in this update, skipping notification", newJob.Name)
				return
			}

			if v, ok := notifiedJobs.Load(newJob.UID); ok && v.(bool) {
				klog.Infof("Job %s: Skipping notification - Already notified", newJob.Name)
				return
			}

			annotations := newJob.Spec.Template.Annotations
			jobLogStr := getFinishedJobLogs(kubeclientset, newJob, cronJobName)

			messageParam := notification.MessageTemplateParam{
				JobName:        newJob.Name,
				CronJobName:    cronJobName,
				Namespace:      newJob.Namespace,
				StartTime:      newJob.Status.StartTime,
				CompletionTime: newJob.Status.CompletionTime,
				Log:            jobLogStr,
				Annotations:    annotations,
			}

			jobInfo := monitoring.JobInfo{
				CronJobName: cronJobName,
				Name:        newJob.Name,
				Namespace:   newJob.Namespace,
				Annotations: newJob.Spec.Template.Annotations,
			}

			if newSucceeded {
				klog.Infof("Job succeeded: Name: %s: Status: %v", newJob.Name, newJob.Status)
				for name, n := range notifications {
					if err := n.NotifySuccess(messageParam); err != nil {
						klog.Errorf("Failed %s notification for job %s: %v", name, newJob.Name, err)
					}
				}
				if os.Getenv("DATADOG_ENABLE") == "true" {
					if err := datadogSubscription.SuccessEvent(jobInfo); err != nil {
						klog.Errorf("Fail event subscribe.: %v", err)
					}
				}
			} else {
				klog.Infof("Job failed: Name: %s: Status: %v", newJob.Name, newJob.Status)
				for name, n := range notifications {
					if err := n.NotifyFailed(messageParam); err != nil {
						klog.Errorf("Failed %s failure notification for job %s: %v", name, newJob.Name, err)
					}
				}
				if os.Getenv("DATADOG_ENABLE") == "true" {
					if err := datadogSubscription.FailEvent(jobInfo); err != nil {
						klog.Errorf("Fail event subscribe.: %v", err)
					}
				}
			}

			notifiedJobs.Store(newJob.UID, true)
		},
		DeleteFunc: func(obj any) {
			deletedJob, ok := deletedJobFromObj(obj)
			if !ok {
				klog.Errorf("Unexpected object on job delete: %T", obj)
				return
			}
			notifiedJobs.Delete(deletedJob.UID)
		},
	}))

	return controller
}

// asyncHandler runs add/update handlers in their own goroutine so that a job
// waiting for its pod does not block notifications for other jobs.
func asyncHandler(h cache.ResourceEventHandlerFuncs) cache.ResourceEventHandlerFuncs {
	return cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			go h.AddFunc(obj)
		},
		UpdateFunc: func(oldObj, newObj any) {
			go h.UpdateFunc(oldObj, newObj)
		},
		DeleteFunc: h.DeleteFunc,
	}
}

// deletedJobFromObj unwraps the tombstone the informer delivers when a job
// was deleted while the watch was disconnected.
func deletedJobFromObj(obj any) (*batchv1.Job, bool) {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}
	job, ok := obj.(*batchv1.Job)
	return job, ok
}

// Run is Kubernetes Controller execute method
func (c *Controller) Run(stopCh <-chan struct{}) error {
	defer utilruntime.HandleCrash()

	klog.Info("Starting kubernetes job notify controller")

	klog.Info("Waiting for informer caches to sync")
	if ok := cache.WaitForCacheSync(stopCh, c.jobsSynced); !ok {
		return fmt.Errorf("failed to wait for caches to sync")
	}

	klog.Info("Started workers")
	<-stopCh
	klog.Info("Shutting down workers")

	return nil
}

// jobFinishedTransition reports whether the job reached its terminal
// Complete or Failed condition between oldJob and newJob.
func jobFinishedTransition(oldJob, newJob *batchv1.Job) (succeeded, failed bool) {
	succeeded = !jobConditionTrue(oldJob, batchv1.JobComplete) && jobConditionTrue(newJob, batchv1.JobComplete)
	failed = !jobConditionTrue(oldJob, batchv1.JobFailed) && jobConditionTrue(newJob, batchv1.JobFailed)
	return succeeded, failed
}

func jobConditionTrue(job *batchv1.Job, conditionType batchv1.JobConditionType) bool {
	for _, c := range job.Status.Conditions {
		if c.Type == conditionType && c.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

// jobPodLookupBackoff bounds how long the start notification waits for the
// job controller to create the first pod.
var jobPodLookupBackoff = wait.Backoff{Duration: time.Second, Factor: 2, Steps: 6}

// waitForJobPod retries getPodFromControllerUID because a job is often added
// before the job controller has created its pod.
func waitForJobPod(clientset kubernetes.Interface, job *batchv1.Job) (corev1.Pod, error) {
	var pod corev1.Pod
	var lastErr error
	err := wait.ExponentialBackoff(jobPodLookupBackoff, func() (bool, error) {
		pod, lastErr = getPodFromControllerUID(clientset, job)
		return lastErr == nil, nil
	})
	if err != nil {
		return corev1.Pod{}, lastErr
	}
	return pod, nil
}

func getPodFromControllerUID(kubeclientset kubernetes.Interface, job *batchv1.Job) (corev1.Pod, error) {
	labelSelector := metav1.LabelSelector{MatchLabels: map[string]string{searchLabel: string(job.UID)}}
	jobPodList, err := kubeclientset.CoreV1().Pods(job.Namespace).List(context.TODO(), metav1.ListOptions{
		LabelSelector: labels.Set(labelSelector.MatchLabels).String(),
	})
	if err != nil {
		return corev1.Pod{}, err
	}
	if jobPodList.Size() == 0 {
		return corev1.Pod{}, fmt.Errorf("failed get pod list JobPodListSize: %v", jobPodList.Size())
	}
	if len(jobPodList.Items) == 0 {
		return corev1.Pod{}, fmt.Errorf("failed get pod list jobPodList.Items): %v", jobPodList.Items)
	}
	// Pods are listed by name, which has a random suffix, so pick the most
	// recently created attempt explicitly.
	jobPod := jobPodList.Items[0]
	for _, p := range jobPodList.Items[1:] {
		if !p.CreationTimestamp.Before(&jobPod.CreationTimestamp) {
			jobPod = p
		}
	}
	return jobPod, nil
}

func getCronJobNameFromOwnerReferences(job *batchv1.Job) string {
	for _, ref := range job.OwnerReferences {
		if ref.Kind == "CronJob" {
			return ref.Name
		}
	}
	return ""
}

// getFinishedJobLogs returns the logs of the job's latest pod, or "" when no
// pod is found so that the result is still notified. It does not wait for the
// pod to run: the job has already finished, and a pod that never started
// (e.g. killed by activeDeadlineSeconds while Pending) is deleted.
func getFinishedJobLogs(clientset kubernetes.Interface, job *batchv1.Job, cronJobName string) string {
	jobPod, err := getPodFromControllerUID(clientset, job)
	if err != nil {
		klog.Errorf("Get pods failed, notifying without logs: %v", err)
		return ""
	}
	return getJobLogs(clientset, jobPod, cronJobName, getLogMode(job.Spec.Template.Annotations, logModeAnnotationName))
}

func getLogMode(annotations map[string]string, annotationName string) logMode {
	a, ok := annotations[annotationName]
	if !ok {
		return ownerContainer
	}
	switch a {
	case "OwnerContainer":
		return ownerContainer
	case "PodOnly":
		return podOnly
	case "PodContainers":
		return podContainers
	default:
		return ownerContainer
	}
}

func getJobLogs(clientset kubernetes.Interface, pod corev1.Pod, cronJobName string, mode logMode) string {
	switch mode {
	case podContainers:
		if len(pod.Spec.Containers) == 1 {
			return getPodLogs(clientset, pod, pod.Spec.Containers[0].Name)
		}

		b := strings.Builder{}
		for _, c := range pod.Spec.Containers {
			b.WriteString(fmt.Sprintf("Container %s logs:\r\n%s\r\n", c.Name, getPodLogs(clientset, pod, c.Name)))
		}
		return b.String()
	case podOnly:
		return getPodLogs(clientset, pod, "")
	default:
		return getPodLogs(clientset, pod, cronJobName)
	}
}

// maxPodLogBytes caps the log kept per container. The tail is kept because
// failures usually show up at the end of the log.
const maxPodLogBytes = 1 << 20

const truncatedLogPrefix = "... (log truncated, showing the last 1MiB)\n"

func getPodLogs(clientset kubernetes.Interface, pod corev1.Pod, containerName string) string {
	req := clientset.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{Container: containerName})
	podLogs, err := req.Stream(context.TODO())
	if err != nil {
		return err.Error()
	}
	defer podLogs.Close()

	str, err := readTail(podLogs, maxPodLogBytes)
	if err != nil {
		return err.Error()
	}
	return str
}

// readTail reads r to the end, keeping only the last max bytes in memory.
func readTail(r io.Reader, max int) (string, error) {
	w := &tailWriter{max: max}
	if _, err := io.Copy(w, r); err != nil {
		return "", err
	}
	if w.truncated {
		return truncatedLogPrefix + string(w.buf), nil
	}
	return string(w.buf), nil
}

type tailWriter struct {
	buf       []byte
	max       int
	truncated bool
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	if over := len(w.buf) - w.max; over > 0 {
		w.buf = w.buf[over:]
		w.truncated = true
	}
	return len(p), nil
}

func waitForPodRunning(clientset kubernetes.Interface, pod corev1.Pod) error {
	pollInterval := 10 * time.Second

	timeout := 20 * time.Minute
	deadline := time.Now().Add(timeout)

	for {
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout waiting for pod to become running")
		}

		pod, err := clientset.CoreV1().Pods(pod.Namespace).Get(context.TODO(), pod.Name, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("error getting pod: %v", err)
		}

		if pod.Status.Phase != corev1.PodPending {
			return nil
		}

		time.Sleep(pollInterval)
	}
}
